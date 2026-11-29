// Package worktree manages isolated Git worktrees, .worktreeinclude file copies,
// and per-worktree diffs for wadad.
package worktree

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"sync"

	"wada-desktop-go/internal/protocol"
)

const maxPatchBytes = 256 << 10

// DefaultBranchPrefix is the namespace for branches created by Wada.
const DefaultBranchPrefix = "wada/"

// Manager manages Git worktrees and the directory for new checkouts.
type Manager struct {
	directory    string
	branchPrefix string
	mu           sync.Mutex
	forge        *Forge
}

// New creates a Git worktree manager storing worktrees inside dataDir.
func New(dataDir string) *Manager {
	return newManager(filepath.Join(dataDir, "worktrees"), DefaultBranchPrefix)
}

// NewAt stores new worktrees under directory and prefixes new branch names
// with branchPrefix. An empty prefix creates unqualified branch names.
func NewAt(ctx context.Context, directory, branchPrefix string) (*Manager, error) {
	if branchPrefix != "" && !strings.HasSuffix(branchPrefix, "/") {
		branchPrefix += "/"
	}
	if branchPrefix != "" && branchPrefix != DefaultBranchPrefix {
		if _, err := gitOut(ctx, ".", "check-ref-format", "--branch", branchPrefix+"wada-check"); err != nil {
			return nil, fmt.Errorf("worktree: invalid branch prefix %q: %w", branchPrefix, err)
		}
	}
	return newManager(directory, branchPrefix), nil
}

func newManager(directory, branchPrefix string) *Manager {
	return &Manager{directory: filepath.Clean(directory), branchPrefix: branchPrefix, forge: newForge()}
}

// RepoRoot resolves the top-level Git repository root containing dir.
func (m *Manager) RepoRoot(ctx context.Context, dir string) (string, error) {
	if strings.TrimSpace(dir) == "" {
		return "", errors.New("worktree: directory is required")
	}
	out, err := gitOut(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", fmt.Errorf("worktree: not a git repository (%s): %w", dir, err)
	}
	root := strings.TrimSpace(out)
	if resolved, rerr := filepath.EvalSymlinks(root); rerr == nil {
		return resolved, nil
	}
	return filepath.Clean(root), nil
}

// List returns all worktrees belonging to dir's repository.
func (m *Manager) List(ctx context.Context, dir string) ([]protocol.WorktreeInfo, error) {
	root, err := m.RepoRoot(ctx, dir)
	if err != nil {
		return nil, err
	}
	raw, err := gitOut(ctx, root, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return nil, err
	}
	var result []protocol.WorktreeInfo
	blocks := strings.Split(raw, "\x00\x00")
	for i, blk := range blocks {
		if blk == "" {
			continue
		}
		var info protocol.WorktreeInfo
		info.RepoRoot = root
		info.IsMain = i == 0
		for _, line := range strings.Split(blk, "\x00") {
			switch {
			case strings.HasPrefix(line, "worktree "):
				p := filepath.Clean(strings.TrimPrefix(line, "worktree "))
				if resolved, rerr := filepath.EvalSymlinks(p); rerr == nil {
					p = resolved
				}
				info.Path = p
			case strings.HasPrefix(line, "HEAD "):
				info.HeadCommit = strings.TrimSpace(strings.TrimPrefix(line, "HEAD "))
			case strings.HasPrefix(line, "branch "):
				br := strings.TrimSpace(strings.TrimPrefix(line, "branch "))
				info.Branch = strings.TrimPrefix(br, "refs/heads/")
			}
		}
		if info.Path != "" {
			if st, serr := gitOut(ctx, info.Path, "status", "--porcelain"); serr == nil && strings.TrimSpace(st) != "" {
				info.Dirty = true
			}
			result = append(result, info)
		}
	}
	return result, nil
}

// Remove deletes a secondary worktree created for dir's repository.
// It refuses to delete the main checkout.
func (m *Manager) Remove(ctx context.Context, dir, wtPath string, force bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if strings.TrimSpace(wtPath) == "" {
		return errors.New("worktree: path is required")
	}
	root, err := m.RepoRoot(ctx, dir)
	if err != nil {
		return err
	}
	target := filepath.Clean(wtPath)
	if resolved, rerr := filepath.EvalSymlinks(target); rerr == nil {
		target = resolved
	}
	if target == root {
		return errors.New("worktree: refusing to remove main checkout")
	}

	list, err := m.List(ctx, root)
	if err != nil {
		return err
	}
	allowed := false
	for _, wt := range list {
		if wt.Path == target {
			if wt.IsMain {
				return errors.New("worktree: refusing to remove main checkout")
			}
			allowed = true
			break
		}
	}
	if !allowed {
		return errors.New("worktree: path is not a registered secondary worktree")
	}

	args := []string{"worktree", "remove"}
	if force {
		args = append(args, "--force")
	}
	args = append(args, target)
	if _, err := gitOut(ctx, root, args...); err != nil {
		return fmt.Errorf("worktree remove failed: %w", err)
	}
	return nil
}

// Diff returns uncommitted file changes (modified, added, deleted, untracked) inside dir.
func (m *Manager) Diff(ctx context.Context, dir string) ([]protocol.FileChange, error) {
	// --untracked-files=all lists the files inside a new directory, not just the directory.
	statusOut, err := gitOut(ctx, dir, "status", "--porcelain", "-z", "--untracked-files=all")
	if err != nil {
		return nil, err
	}
	if statusOut == "" {
		return nil, nil
	}

	hasHEAD := true
	if _, err := gitOut(ctx, dir, "rev-parse", "--verify", "HEAD"); err != nil {
		hasHEAD = false
	}

	entries := strings.Split(strings.TrimSuffix(statusOut, "\x00"), "\x00")
	var changes []protocol.FileChange
	for i := 0; i < len(entries); i++ {
		entry := entries[i]
		if len(entry) < 4 {
			continue
		}
		xy := entry[:2]
		rel := filepath.ToSlash(entry[3:])
		// Rename/copy entries have an additional NUL-terminated original path right after.
		if xy[0] == 'R' || xy[0] == 'C' || xy[1] == 'R' || xy[1] == 'C' {
			if i+1 < len(entries) {
				i++
			}
		}

		if xy == "??" {
			patch, added := untrackedPatch(dir, rel)
			changes = append(changes, protocol.FileChange{
				Path:   rel,
				Status: protocol.FileAdded,
				Added:  added,
				Patch:  patch,
			})
			continue
		}

		var status protocol.FileStatus
		switch {
		case xy[0] == 'D' || xy[1] == 'D':
			status = protocol.FileDeleted
		case xy[0] == 'A' || xy[1] == 'A':
			status = protocol.FileAdded
		default:
			status = protocol.FileModified
		}

		var patch string
		if hasHEAD {
			patch, _ = gitOut(ctx, dir, "diff", "HEAD", "--", rel)
		} else {
			patch, _ = gitOut(ctx, dir, "diff", "--cached", "--", rel)
		}
		if len(patch) > maxPatchBytes {
			patch = patch[:maxPatchBytes] + "\n... [truncated]"
		}
		added, removed := countPatchLines(patch)
		changes = append(changes, protocol.FileChange{
			Path:    rel,
			Status:  status,
			Added:   added,
			Removed: removed,
			Patch:   patch,
		})
	}
	return changes, nil
}

func gitOut(ctx context.Context, dir string, args ...string) (string, error) {
	cmdArgs := append([]string{"-C", dir}, args...)
	cmd := exec.CommandContext(ctx, "git", cmdArgs...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", errors.New(msg)
	}
	return stdout.String(), nil
}

func sanitizeSlug(name string) string {
	var b strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			lastDash = false
		} else if !lastDash && b.Len() > 0 {
			b.WriteByte('-')
			lastDash = true
		}
		if b.Len() >= 32 {
			break
		}
	}
	s := strings.Trim(b.String(), "-")
	if s == "" {
		return "task"
	}
	return s
}

func randomHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// applyWorktreeInclude copies the files of repoRoot's checkout that
// .worktreeinclude lists, and Git doesn't track, into the worktree at dest.
func applyWorktreeInclude(ctx context.Context, repoRoot, dest string) error {
	source, err := os.OpenRoot(repoRoot)
	if err != nil {
		return err
	}
	defer source.Close()
	raw, err := source.ReadFile(".worktreeinclude")
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}

	var patterns []string
	for _, line := range strings.Split(string(raw), "\n") {
		p := strings.TrimSpace(line)
		if p == "" || strings.HasPrefix(p, "#") {
			continue
		}
		p = strings.TrimPrefix(filepath.ToSlash(p), "./")
		if strings.HasPrefix(p, "/") || !filepath.IsLocal(filepath.FromSlash(strings.TrimSuffix(p, "/"))) {
			continue
		}
		patterns = append(patterns, p)
	}
	if len(patterns) == 0 {
		return nil
	}

	target, err := os.OpenRoot(dest)
	if err != nil {
		return err
	}
	defer target.Close()

	// Only files Git doesn't track are copied: a tracked file comes with the
	// new worktree's checkout, in its branch's version, and a file that
	// checkout already has is left as it is.
	out, err := gitOut(ctx, repoRoot, "ls-files", "--others", "-z")
	if err != nil {
		return err
	}
	for _, rel := range strings.Split(strings.TrimSuffix(out, "\x00"), "\x00") {
		local := filepath.FromSlash(rel)
		if rel == "" || !filepath.IsLocal(local) || !matchesAnyInclude(rel, patterns) {
			continue
		}
		if err := copyIncludedFile(source, target, local); err != nil {
			return err
		}
	}
	return nil
}

func matchesAnyInclude(rel string, patterns []string) bool {
	base := path.Base(rel)
	for _, pat := range patterns {
		dirPat := strings.HasSuffix(pat, "/")
		trimmed := strings.TrimSuffix(pat, "/")
		if dirPat && (rel == trimmed || strings.HasPrefix(rel, trimmed+"/")) {
			return true
		}
		if matched, _ := path.Match(trimmed, rel); matched {
			return true
		}
		if !strings.Contains(trimmed, "/") {
			if matched, _ := path.Match(trimmed, base); matched {
				return true
			}
		}
		if rel == trimmed || strings.HasPrefix(rel, trimmed+"/") {
			return true
		}
	}
	return false
}

func copyIncludedFile(source, target *os.Root, name string) error {
	info, err := source.Lstat(name)
	if err != nil || !info.Mode().IsRegular() {
		return nil
	}
	parent := filepath.Dir(name)
	for dir := parent; dir != "."; dir = filepath.Dir(dir) {
		info, err := target.Lstat(dir)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return fmt.Errorf("worktree include parent %s is not a directory", dir)
		}
	}
	if err := target.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	in, err := source.Open(name)
	if err != nil {
		return err
	}
	defer in.Close()
	actual, err := in.Stat()
	if err != nil {
		return err
	}
	if !os.SameFile(info, actual) {
		return fmt.Errorf("worktree include source %s changed during copy", name)
	}
	out, err := target.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_EXCL, info.Mode().Perm())
	if errors.Is(err, os.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Close())
}

func untrackedPatch(dir, rel string) (string, int) {
	full := filepath.Join(dir, filepath.FromSlash(rel))
	data, err := os.ReadFile(full)
	if err != nil {
		return "", 0
	}
	truncated := false
	if len(data) > maxPatchBytes {
		data = data[:maxPatchBytes]
		truncated = true
	}
	if bytes.IndexByte(data, 0) >= 0 {
		return fmt.Sprintf("Binary file %s added", rel), 0
	}
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if len(data) == 0 {
		lines = nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "--- /dev/null\n+++ b/%s\n@@ -0,0 +1,%d @@\n", rel, len(lines))
	for _, line := range lines {
		b.WriteByte('+')
		b.WriteString(line)
		b.WriteByte('\n')
	}
	if truncated {
		b.WriteString("... [truncated]\n")
	}
	return b.String(), len(lines)
}

// countPatchLines counts a unified diff's added and removed lines. Only lines
// inside hunks count, so a "---" or "+++" there is content, not a file header.
func countPatchLines(patch string) (added, removed int) {
	inHunk := false
	for _, line := range strings.Split(patch, "\n") {
		switch {
		case strings.HasPrefix(line, "@@"):
			inHunk = true
		case strings.HasPrefix(line, "diff "):
			inHunk = false // the next file's header
		case !inHunk:
		case strings.HasPrefix(line, "+"):
			added++
		case strings.HasPrefix(line, "-"):
			removed++
		}
	}
	return added, removed
}
