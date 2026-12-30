package gitdiff

import (
	"strings"
	"testing"
)

// 85e2c6c: file headers count only when they occur as hunk content.
func FuzzCountLines(f *testing.F) {
	f.Add("-- old", "++ new", uint8(2))
	f.Add("diff --git", "@@", uint8(1))
	f.Fuzz(func(t *testing.T, before, after string, n uint8) {
		if len(before)+len(after) > 4096 {
			return
		}
		old, newLines := strings.Split(before, "\n"), strings.Split(after, "\n")
		files := int(n%8) + 1
		file := "diff --git a/a b/a\n--- a/a\n+++ b/a\n@@ -1 +1 @@\n-" + strings.Join(old, "\n-") + "\n+" + strings.Join(newLines, "\n+") + "\n"
		a, d := CountLines(strings.Repeat(file, files))
		if a != files*len(newLines) || d != files*len(old) {
			t.Fatalf("counts +%d -%d", a, d)
		}
	})
}
