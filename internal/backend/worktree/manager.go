// Package worktree manages isolated Git worktrees, .worktreeinclude file copies,
// and per-worktree diffs for Wada.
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

	"wada-desktop-go/internal/backend/dto"
	gitpatch "wada-desktop-go/internal/gitdiff"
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
func (m *Manager) List(ctx context.Context, dir string) ([]dto.WorktreeInfo, error) {
	root, err := m.RepoRoot(ctx, dir)
	if err != nil {
		return nil, err
	}
	raw, err := gitOut(ctx, root, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return nil, err
	}
	var result []dto.WorktreeInfo
	blocks := strings.Split(raw, "\x00\x00")
	for i, blk := range blocks {
		if blk == "" {
			continue
		}
		var info dto.WorktreeInfo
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
func (m *Manager) Diff(ctx context.Context, dir string) ([]dto.FileChange, error) {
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
	type statusEntry struct{ xy, rel string }
	var parsed []statusEntry
	var tracked []string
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
		parsed = append(parsed, statusEntry{xy: xy, rel: rel})
		if xy != "??" {
			tracked = append(tracked, rel)
		}
	}
	patches, batched := diffPatches(ctx, dir, hasHEAD, tracked)

	var changes []dto.FileChange
	for _, e := range parsed {
		xy, rel := e.xy, e.rel
		if xy == "??" {
			patch, added := untrackedPatch(dir, rel)
			changes = append(changes, dto.FileChange{
				Path:   rel,
				Status: dto.FileAdded,
				Added:  added,
				Patch:  patch,
			})
			continue
		}

		var status dto.FileStatus
		switch {
		case xy[0] == 'D' || xy[1] == 'D':
			status = dto.FileDeleted
		case xy[0] == 'A' || xy[1] == 'A':
			status = dto.FileAdded
		default:
			status = dto.FileModified
		}

		var patch string
		if batched {
			patch = patches[rel]
		} else if hasHEAD {
			patch, _ = gitOut(ctx, dir, "diff", "HEAD", "--", rel)
		} else {
			patch, _ = gitOut(ctx, dir, "diff", "--cached", "--", rel)
		}
		if len(patch) > maxPatchBytes {
			patch = patch[:maxPatchBytes] + "\n... [truncated]"
		}
		added, removed := gitpatch.CountLines(patch)
		changes = append(changes, dto.FileChange{
			Path:    rel,
			Status:  status,
			Added:   added,
			Removed: removed,
			Patch:   patch,
		})
	}
	return changes, nil
}

// diffPatches reads the tracked working-tree patches in batched diff calls.
// It returns ok=false when the output is unusual, so callers fall back to one
// diff per path.
func diffPatches(ctx context.Context, dir string, hasHEAD bool, paths []string) (map[string]string, bool) {
	result := map[string]string{}
	for len(paths) > 0 {
		n, size := 0, 0
		for n < len(paths) && n < 128 && (n == 0 || size+len(paths[n]) < 64<<10) {
			size += len(paths[n]) + 1
			n++
		}
		chunk := paths[:n]
		paths = paths[n:]
		args := []string{"diff", "--numstat", "-z", "--patch", "--no-renames"}
		if hasHEAD {
			args = append(args, "HEAD")
		} else {
			args = append(args, "--cached")
		}
		args = append(args, "--")
		args = append(args, chunk...)
		out, truncated, err := gitOutLimit(ctx, dir, 4<<20, args...)
		if err != nil || truncated {
			return nil, false
		}
		files, ok := gitpatch.SplitNumstatPatch(out)
		if !ok || len(files) > len(chunk) {
			return nil, false
		}
		for _, f := range files {
			result[f.Path] = f.Patch
		}
	}
	return result, true
}

func gitOut(ctx context.Context, dir string, args ...string) (string, error) {
	out, _, err := gitOutLimit(ctx, dir, 0, args...)
	return out, err
}

func gitOutLimit(ctx context.Context, dir string, limit int, args ...string) (string, bool, error) {
	cmdArgs := append([]string{"-C", dir}, args...)
	cmd := exec.CommandContext(ctx, "git", cmdArgs...)
	var stdout gitOutput
	stdout.limit = limit
	var stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", false, errors.New(msg)
	}
	return stdout.buf.String(), stdout.truncated, nil
}

type gitOutput struct {
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (o *gitOutput) Write(p []byte) (int, error) {
	n := len(p)
	if o.limit > 0 {
		remaining := o.limit - o.buf.Len()
		if n > remaining {
			o.truncated = true
			if remaining < 0 {
				remaining = 0
			}
			p = p[:remaining]
		}
	}
	_, _ = o.buf.Write(p)
	return n, nil
}

func (o *gitOutput) ReadFrom(r io.Reader) (int64, error) {
	if o.limit <= 0 {
		return o.buf.ReadFrom(r)
	}
	remaining := int64(o.limit - o.buf.Len())
	if remaining < 0 {
		remaining = 0
	}
	n, err := io.Copy(&o.buf, io.LimitReader(r, remaining))
	if err != nil || n < remaining {
		return n, err
	}
	var probe [1]byte
	k, err := r.Read(probe[:])
	if k > 0 {
		o.truncated = true
		rest, derr := io.Copy(io.Discard, r)
		n += int64(k) + rest
		if derr != nil {
			return n, derr
		}
		return n, nil
	}
	if err == io.EOF {
		return n, nil
	}
	return n, err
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
	file, err := os.OpenInRoot(dir, filepath.FromSlash(rel))
	if err != nil {
		return "", 0
	}
	defer file.Close()
	// Check for binary content as we go. One extra byte distinguishes an
	// exactly full preview from a longer file without reading the rest.
	var scratch [8192]byte
	var data []byte
	for len(data) <= maxPatchBytes {
		want := min(len(scratch), maxPatchBytes+1-len(data))
		n, err := file.Read(scratch[:want])
		if err != nil && err != io.EOF {
			return "", 0
		}
		if limit := min(n, maxPatchBytes-len(data)); limit > 0 && bytes.IndexByte(scratch[:limit], 0) >= 0 {
			return "Binary file " + rel + " added", 0
		}
		if cap(data) == 0 && n > 0 {
			capHint := maxPatchBytes + 1
			if info, serr := file.Stat(); serr == nil && info.Size() < int64(capHint) {
				capHint = int(info.Size())
			}
			data = make([]byte, 0, capHint)
		}
		data = append(data, scratch[:min(n, maxPatchBytes+1-len(data))]...)
		if err == io.EOF {
			break
		}
	}
	truncated := len(data) > maxPatchBytes
	if truncated {
		data = data[:maxPatchBytes]
	}
	lines := 0
	if len(data) > 0 {
		trimmed := data
		if trimmed[len(trimmed)-1] == '\n' {
			trimmed = trimmed[:len(trimmed)-1]
		}
		lines = 1 + bytes.Count(trimmed, []byte{'\n'})
	}
	var b strings.Builder
	b.Grow(len(data) + lines + len(rel) + 64)
	fmt.Fprintf(&b, "--- /dev/null\n+++ b/%s\n@@ -0,0 +1,%d @@\n", rel, lines)
	if len(data) > 0 {
		trimmed := data
		if trimmed[len(trimmed)-1] == '\n' {
			trimmed = trimmed[:len(trimmed)-1]
		}
		for {
			i := bytes.IndexByte(trimmed, '\n')
			line := trimmed
			if i >= 0 {
				line = trimmed[:i]
			}
			b.WriteByte('+')
			b.Write(line)
			b.WriteByte('\n')
			if i < 0 {
				break
			}
			trimmed = trimmed[i+1:]
		}
	}
	if truncated {
		b.WriteString("... [truncated]\n")
	}
	return b.String(), lines
}
