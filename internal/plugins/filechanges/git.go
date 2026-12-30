package filechanges

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"wada-desktop-go/internal/contract/agent"
	gitpatch "wada-desktop-go/internal/gitdiff"
)

const gitOutputLimit = 256 << 10

// gitChanges reads the whole local repository containing directory. Staged and
// unstaged patches stay separate so opposing edits never hide one another.
func gitChanges(ctx context.Context, directory string) ([]agent.FileChange, error) {
	if !filepath.IsAbs(directory) {
		return nil, errors.New("choose a local project folder to see Git changes")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	root, _, err := readGit(ctx, directory, "rev-parse", "--show-toplevel")
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return nil, errors.New("git isn’t installed on this machine")
		}
		return nil, errors.New("the conversation folder isn’t a local Git repository")
	}
	root = strings.TrimSuffix(root, "\n")
	status, truncated, err := readGit(ctx, root, "status", "--porcelain=v1", "-z", "--untracked-files=all", "--no-renames")
	if err != nil {
		return nil, errors.New("couldn’t read local Git changes")
	}
	if truncated {
		return nil, errors.New("too many Git changes to display")
	}
	type entry struct{ xy, path string }
	var entries []entry
	var staged, unstaged []string
	for _, raw := range strings.Split(status, "\x00") {
		if raw == "" {
			continue
		}
		if len(raw) < 4 || raw[2] != ' ' {
			return nil, errors.New("couldn’t read Git file status")
		}
		e := entry{xy: raw[:2], path: raw[3:]}
		entries = append(entries, e)
		if e.xy == "??" || strings.Contains(e.xy, "U") || e.xy == "AA" || e.xy == "DD" {
			continue
		}
		if e.xy[0] != ' ' {
			staged = append(staged, e.path)
		}
		if e.xy[1] != ' ' {
			unstaged = append(unstaged, e.path)
		}
	}
	var repo *os.Root
	if fsRoot, rerr := os.OpenRoot(root); rerr == nil {
		repo = fsRoot
		defer repo.Close()
	}
	stagedDiffs, stagedOK := batchDiff(ctx, root, "Staged changes", staged, "--cached")
	unstagedDiffs, unstagedOK := batchDiff(ctx, root, "Unstaged changes", unstaged)

	var changes []agent.FileChange
	previewBytes := 0
	paths := map[string]int{}
	for _, e := range entries {
		xy, path := e.xy, e.path
		change := agent.FileChange{Path: path}
		switch {
		case xy == "??" || strings.Contains(xy, "A"):
			change.Status = agent.FileAdded
		case strings.Contains(xy, "D"):
			change.Status = agent.FileDeleted
		}
		if xy == "??" {
			// Git lists a nested repository as one untracked directory. Avoid
			// recursively diffing its contents against /dev/null.
			if strings.HasSuffix(path, "/") {
				change.Patch = "Untracked directory"
			} else if repo != nil {
				if patch, added, removed, ok := untrackedDiff(repo, path); ok {
					change.Added, change.Removed = added, removed
					change.Patch = "Untracked file\n" + strings.TrimLeft(patch, "\n")
				} else {
					err = gitPatch(ctx, root, &change, "Untracked file", "--no-index", "--", os.DevNull, filepath.Join(root, path))
				}
			} else {
				err = gitPatch(ctx, root, &change, "Untracked file", "--no-index", "--", os.DevNull, filepath.Join(root, path))
			}
		} else if strings.Contains(xy, "U") || xy == "AA" || xy == "DD" {
			change.Status = agent.FileModified
			err = gitPatch(ctx, root, &change, "Unmerged changes (ours)", "--ours", "--", path)
		} else {
			if xy[0] != ' ' {
				if stagedOK {
					applyBatched(&change, stagedDiffs[path])
				} else {
					err = gitPatch(ctx, root, &change, "Staged changes", "--cached", "--", path)
				}
			}
			if err == nil && xy[1] != ' ' {
				if unstagedOK {
					applyBatched(&change, unstagedDiffs[path])
				} else {
					err = gitPatch(ctx, root, &change, "Unstaged changes", "--", path)
				}
			}
		}
		if err != nil {
			return nil, errors.New("couldn’t read local Git changes")
		}
		previewBytes += len(change.Patch)
		if previewBytes > 4<<20 {
			change.Patch = "Diff preview omitted: repository preview limit reached"
		}
		// A staged deletion and an untracked replacement can be separate
		// status records for the same path. Keep one row and both patches.
		if i, found := paths[path]; found {
			existing := &changes[i]
			existing.Status = agent.FileModified
			existing.Added += change.Added
			existing.Removed += change.Removed
			existing.Patch += "\n" + change.Patch
		} else {
			paths[path] = len(changes)
			changes = append(changes, change)
		}
	}
	return changes, nil
}

type patchResult struct {
	added, removed int
	body           string
}

// batchDiff reads one `git diff --numstat -z --patch` per chunk of paths.
// It returns ok=false when the output is truncated or unusual, so the caller
// can fall back to one diff per path.
func batchDiff(ctx context.Context, root, label string, paths []string, extra ...string) (map[string]patchResult, bool) {
	result := map[string]patchResult{}
	for len(paths) > 0 {
		n, size := 0, 0
		for n < len(paths) && n < 128 && (n == 0 || size+len(paths[n]) < 64<<10) {
			size += len(paths[n]) + 1
			n++
		}
		chunk := paths[:n]
		paths = paths[n:]
		options := []string{"diff", "--numstat", "-z", "--patch", "--no-color", "--no-ext-diff", "--no-textconv", "--no-renames", "--no-relative"}
		args := append(options, extra...)
		args = append(args, "--")
		args = append(args, chunk...)
		out, truncated, err := readGitLimit(ctx, root, 8<<20, args...)
		if err != nil || truncated {
			return nil, false
		}
		files, ok := gitpatch.SplitNumstatPatch(out)
		if !ok || len(files) > len(chunk) {
			return nil, false
		}
		for _, f := range files {
			patch := f.Patch
			truncated := len(patch) > gitOutputLimit
			if truncated {
				patch = patch[:gitOutputLimit]
			}
			body := label + "\n" + strings.TrimLeft(patch, "\n")
			if truncated {
				body += "\nDiff preview truncated\n"
			}
			result[f.Path] = patchResult{added: f.Added, removed: f.Removed, body: body}
		}
	}
	return result, true
}

func applyBatched(change *agent.FileChange, part patchResult) {
	if part.body == "" {
		return
	}
	change.Added += part.added
	change.Removed += part.removed
	if change.Patch != "" {
		change.Patch += "\n"
	}
	change.Patch += part.body
}

// Each call is for a single literal path, with rename detection off: numstat
// supplies the full counts even when the following patch preview is truncated.
func gitPatch(ctx context.Context, root string, change *agent.FileChange, label string, args ...string) error {
	options := []string{"diff", "--numstat", "-z", "--patch", "--no-color", "--no-ext-diff", "--no-textconv", "--no-renames", "--no-relative"}
	out, truncated, err := readGit(ctx, root, append(options, args...)...)
	if err != nil || out == "" {
		return err
	}
	// A single path can have two numstat records while it is unmerged.
	// Unmerged output also has an empty NUL record before the patch.
	for {
		stat, rest, ok := strings.Cut(out, "\x00")
		if !ok {
			break
		}
		out = rest
		if stat == "" {
			break
		}
		fields := strings.SplitN(stat, "\t", 3)
		if len(fields) != 3 {
			return errors.New("invalid Git diff statistics")
		}
		// --no-index can use the two-path numstat format even with renames off.
		if fields[2] == "" {
			for range 2 {
				_, rest, ok := strings.Cut(out, "\x00")
				if !ok {
					return errors.New("missing Git diff path")
				}
				out = rest
			}
		}
		// Git reports '-' for binary files.
		if fields[0] == "-" {
			continue
		}
		added, err := strconv.Atoi(fields[0])
		if err != nil {
			return err
		}
		removed, err := strconv.Atoi(fields[1])
		if err != nil {
			return err
		}
		change.Added += added
		change.Removed += removed
	}
	patch := out
	if truncated {
		patch += "\nDiff preview truncated\n"
	}
	if change.Patch != "" {
		change.Patch += "\n"
	}
	change.Patch += label + "\n" + strings.TrimLeft(patch, "\n")
	return nil
}

// No shell, index refresh, configured diff driver, or filesystem-monitor hook
// runs for these reads. Ignore ambient Git overrides that could select another
// repository or index than the conversation's folder.
func readGit(ctx context.Context, directory string, args ...string) (string, bool, error) {
	return readGitLimit(ctx, directory, gitOutputLimit, args...)
}

func readGitLimit(ctx context.Context, directory string, limit int, args ...string) (string, bool, error) {
	options := []string{"--no-optional-locks", "--literal-pathspecs", "-c", "core.fsmonitor=false", "-C", directory}
	cmd := exec.CommandContext(ctx, "git", append(options, args...)...)
	for _, env := range os.Environ() {
		if !strings.HasPrefix(env, "GIT_") {
			cmd.Env = append(cmd.Env, env)
		}
	}
	cmd.WaitDelay = time.Second
	out := limitedGitOutput{limit: limit}
	cmd.Stdout, cmd.Stderr = &out, io.Discard
	err := cmd.Run()
	// --no-index uses exit 1 to report that the paths differ.
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		for _, arg := range args {
			if arg == "--no-index" {
				err = nil
				break
			}
		}
	}
	return out.buf.String(), out.truncated, err
}

// untrackedDiff makes the same preview and counts as `git diff --no-index
// /dev/null <path>` without spawning Git, counting lines across the whole file
// while keeping only a bounded preview in memory.
func untrackedDiff(root *os.Root, rel string) (patch string, added, removed int, ok bool) {
	name := filepath.FromSlash(rel)
	info, err := root.Lstat(name)
	if err != nil {
		return "", 0, 0, false
	}
	if info.Mode()&os.ModeSymlink != 0 {
		target, err := root.Readlink(name)
		if err != nil {
			return "", 0, 0, false
		}
		return "--- /dev/null\n+++ b/" + rel + "\n@@ -0,0 +1 @@\n+" + target + "\n\\ No newline at end of file\n", 1, 0, true
	}
	if !info.Mode().IsRegular() {
		return "", 0, 0, false
	}
	file, err := root.Open(name)
	if err != nil {
		return "", 0, 0, false
	}
	defer file.Close()
	var preview []byte
	var scratch [32 << 10]byte
	scanned, newlines, total := 0, 0, 0
	var last byte
	for {
		n, rerr := file.Read(scratch[:])
		if n > 0 {
			chunk := scratch[:n]
			if scanned < 8000 {
				if bytes.IndexByte(chunk[:min(n, 8000-scanned)], 0) >= 0 {
					return "--- /dev/null\n+++ b/" + rel + "\nBinary files /dev/null and b/" + rel + " differ\n", 0, 0, true
				}
			}
			scanned += n
			if total == 0 && preview == nil {
				hint := gitOutputLimit + 1
				if info.Size() < int64(hint) {
					hint = int(info.Size())
				}
				preview = make([]byte, 0, hint)
			}
			newlines += bytes.Count(chunk, []byte{'\n'})
			if remaining := gitOutputLimit + 1 - len(preview); remaining > 0 {
				preview = append(preview, chunk[:min(n, remaining)]...)
			}
			total += n
			last = chunk[n-1]
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return "", 0, 0, false
		}
	}
	lines := 0
	if total > 0 {
		lines = newlines
		if last != '\n' {
			lines++
		}
	}
	truncated := len(preview) > gitOutputLimit
	if truncated {
		preview = preview[:gitOutputLimit]
	}
	var b strings.Builder
	b.Grow(len(preview) + lines + len(rel) + 80)
	b.WriteString("--- /dev/null\n+++ b/")
	b.WriteString(rel)
	if lines > 0 {
		b.WriteString("\n@@ -0,0 +1,")
		b.WriteString(strconv.Itoa(lines))
		b.WriteString(" @@\n")
	} else {
		b.WriteByte('\n')
	}
	if len(preview) > 0 {
		trimmed := preview
		if trimmed[len(trimmed)-1] == '\n' {
			trimmed = trimmed[:len(trimmed)-1]
		}
		for {
			i := bytes.IndexByte(trimmed, '\n')
			line := trimmed
			if i >= 0 {
				line = trimmed[:i]
			}
			need := len(line) + 2
			if b.Len()+need > gitOutputLimit {
				remaining := gitOutputLimit - b.Len()
				if remaining > 0 {
					b.WriteByte('+')
					remaining--
					b.Write(line[:min(len(line), remaining)])
					if remaining > len(line) {
						b.WriteByte('\n')
					}
				}
				truncated = true
				break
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
		b.WriteString("\nDiff preview truncated\n")
	}
	return b.String(), lines, 0, true
}

type limitedGitOutput struct {
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (b *limitedGitOutput) Write(p []byte) (int, error) {
	n := len(p)
	remaining := b.limit - b.buf.Len()
	if n > remaining {
		b.truncated = true
		p = p[:remaining]
	}
	if remaining > 0 {
		_, _ = b.buf.Write(p)
	}
	return n, nil
}

func (b *limitedGitOutput) ReadFrom(r io.Reader) (int64, error) {
	remaining := int64(b.limit - b.buf.Len())
	if remaining < 0 {
		remaining = 0
	}
	n, err := io.Copy(&b.buf, io.LimitReader(r, remaining))
	if err != nil || n < remaining {
		return n, err
	}
	var probe [1]byte
	k, err := r.Read(probe[:])
	if k > 0 {
		b.truncated = true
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
