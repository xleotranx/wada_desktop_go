package host

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"wada-desktop-go/internal/backend/dto"
)

const editorMaxBytes = 256 << 10

var errEditorConflict = errors.New("file changed on disk; keep your draft and open the latest version")

// FindWorkspaceFiles lists editable files in an active workspace.
func (h *Backend) FindWorkspaceFiles(ctx context.Context, workspace, query string) ([]string, error) {
	dir, err := h.workspaceDir(workspace, "")
	if err != nil {
		return nil, err
	}
	entries, err := h.orch.FindFiles(ctx, dir, query, 120)
	if err != nil {
		return nil, err
	}
	paths := []string{}
	for _, entry := range entries {
		if _, err := editorPath(entry.Path); !entry.IsDir && err == nil {
			paths = append(paths, entry.Path)
		}
	}
	return paths, nil
}

// OpenWorkspaceFile opens a regular UTF-8 text file in an active workspace.
func (h *Backend) OpenWorkspaceFile(ctx context.Context, workspace, path string) (dto.WorkspaceFile, error) {
	dir, err := h.workspaceDir(workspace, "")
	if err != nil {
		return dto.WorkspaceFile{}, err
	}
	if err := ctx.Err(); err != nil {
		return dto.WorkspaceFile{}, err
	}
	root, name, err := editorParent(dir, path)
	if err != nil {
		return dto.WorkspaceFile{}, err
	}
	defer root.Close()
	data, _, err := editorRead(root, name)
	if err != nil {
		return dto.WorkspaceFile{}, err
	}
	return editorSnapshot(data), nil
}

// SaveWorkspaceFile saves text to a workspace file if its revision still matches.
func (h *Backend) SaveWorkspaceFile(ctx context.Context, workspace, path, text, revision string) (dto.WorkspaceFile, error) {
	workspaceDir, err := h.workspaceDir(workspace, "")
	if err != nil {
		return dto.WorkspaceFile{}, err
	}
	h.editorMu.Lock()
	defer h.editorMu.Unlock()
	if err := ctx.Err(); err != nil {
		return dto.WorkspaceFile{}, err
	}
	dir, name, err := editorParent(workspaceDir, path)
	if err != nil {
		return dto.WorkspaceFile{}, err
	}
	defer dir.Close()
	data, mode, err := editorRead(dir, name)
	if err != nil {
		return dto.WorkspaceFile{}, err
	}
	before := editorSnapshot(data)
	if before.Revision != revision {
		return dto.WorkspaceFile{}, errEditorConflict
	}
	saved, err := editorSave(ctx, dir, name, data, mode, text)
	if err != nil {
		return dto.WorkspaceFile{}, err
	}
	return editorSnapshot(saved), nil
}

func editorPath(path string) (string, error) {
	local, err := filepath.Localize(path)
	if err != nil || path == "." {
		return "", errors.New("enter a file path relative to the workspace")
	}
	for part := range strings.SplitSeq(path, "/") {
		if strings.EqualFold(part, ".git") {
			return "", errors.New("the workspace editor cannot open Git metadata")
		}
	}
	return local, nil
}

func editorParent(directory, path string) (*os.Root, string, error) {
	local, err := editorPath(path)
	if err != nil {
		return nil, "", err
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		return nil, "", err
	}
	defer root.Close()
	parent, name := filepath.Split(local)
	for component := filepath.Clean(parent); component != "."; component = filepath.Dir(component) {
		info, err := root.Lstat(component)
		if err != nil || !info.IsDir() {
			return nil, "", errors.New("the file's parent must be a directory without symbolic links")
		}
	}
	dir, err := root.OpenRoot(filepath.Clean(parent))
	return dir, name, err
}

func editorRead(dir *os.Root, name string) ([]byte, os.FileMode, error) {
	info, err := dir.Lstat(name)
	if err != nil {
		return nil, 0, err
	}
	if !info.Mode().IsRegular() || info.Size() > editorMaxBytes {
		return nil, 0, errors.New("the editor supports regular text files up to 256 KiB")
	}
	f, err := dir.Open(name)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil || !os.SameFile(info, actual) {
		return nil, 0, errEditorConflict
	}
	data, err := io.ReadAll(io.LimitReader(f, editorMaxBytes+1))
	if err != nil {
		return nil, 0, err
	}
	if !validEditorText(string(data)) {
		return nil, 0, errors.New("the editor supports UTF-8 text files up to 256 KiB")
	}
	return data, info.Mode(), nil
}

func validEditorText(text string) bool {
	return len(text) <= editorMaxBytes && utf8.ValidString(text) && !strings.ContainsRune(text, 0)
}

func editorSnapshot(data []byte) dto.WorkspaceFile {
	sum := sha256.Sum256(data)
	return dto.WorkspaceFile{Text: strings.ReplaceAll(string(data), "\r\n", "\n"), Revision: hex.EncodeToString(sum[:])}
}

func editorSave(ctx context.Context, dir *os.Root, name string, before []byte, mode os.FileMode, text string) ([]byte, error) {
	if mode.Perm()&0o222 == 0 {
		return nil, errors.New("the file is read-only")
	}
	original := string(before)
	if strings.Contains(original, "\r\n") && !strings.Contains(strings.ReplaceAll(original, "\r\n", ""), "\n") {
		text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\n", "\r\n")
	}
	if !validEditorText(text) {
		return nil, errors.New("the editor supports UTF-8 text files up to 256 KiB")
	}
	temp := ".wada-edit-" + uuid.NewString()
	f, err := dir.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	defer dir.Remove(temp)
	_, err = io.WriteString(f, text)
	if err == nil {
		err = f.Chmod(mode.Perm())
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return nil, err
	}
	current, currentMode, err := editorRead(dir, name)
	if err != nil || currentMode != mode || string(current) != original {
		return nil, errEditorConflict
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return []byte(text), dir.Rename(temp, name)
}
