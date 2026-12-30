package gitdiff

import (
	"strconv"
	"strings"
)

// FileDiff is one file's part of a `git diff --numstat -z --patch` output.
type FileDiff struct {
	Path           string
	Added, Removed int
	Patch          string
}

// SplitNumstatPatch parses `git diff --numstat -z --patch --no-renames` for
// explicit paths: one single-path numstat record per file followed by the
// matching patch sections. It returns false for any other shape so the caller
// can fall back to one diff per path.
func SplitNumstatPatch(out string) ([]FileDiff, bool) {
	if out == "" {
		return nil, true
	}
	var files []FileDiff
	for {
		stat, rest, ok := strings.Cut(out, "\x00")
		if !ok {
			return nil, false
		}
		out = rest
		if stat == "" {
			break
		}
		fields := strings.SplitN(stat, "\t", 3)
		if len(fields) != 3 || fields[2] == "" {
			return nil, false
		}
		file := FileDiff{Path: fields[2]}
		if fields[0] != "-" {
			added, err := strconv.Atoi(fields[0])
			if err != nil {
				return nil, false
			}
			removed, err := strconv.Atoi(fields[1])
			if err != nil {
				return nil, false
			}
			file.Added, file.Removed = added, removed
		}
		files = append(files, file)
	}
	if !strings.HasPrefix(out, "diff --git ") {
		return nil, false
	}
	for i := range files {
		chunk, rest, ok := cutPatch(out)
		if !ok {
			return nil, false
		}
		files[i].Patch, out = chunk, rest
	}
	if out != "" {
		return nil, false
	}
	return files, true
}

// cutPatch splits off the first `diff --git` section, keeping its trailing
// newline with it.
func cutPatch(out string) (chunk, rest string, ok bool) {
	if out == "" {
		return "", "", false
	}
	if i := strings.Index(out[1:], "\ndiff --git "); i >= 0 {
		end := i + 2
		return out[:end], out[end:], true
	}
	return out, "", true
}
