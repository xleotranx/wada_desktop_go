// Package patch summarizes Git unified diffs.
package gitdiff

import "strings"

// CountLines counts a unified diff's added and removed lines. Only lines
// inside hunks count, so a "---" or "+++" there is content, not a file header.
func CountLines(patch string) (added, removed int) {
	inHunk := false
	for line := range strings.SplitSeq(patch, "\n") {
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
