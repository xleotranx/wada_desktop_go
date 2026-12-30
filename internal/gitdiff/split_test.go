package gitdiff

import (
	"strings"
	"testing"
)

func TestSplitNumstatPatch(t *testing.T) {
	if files, ok := SplitNumstatPatch(""); !ok || len(files) != 0 {
		t.Fatalf("empty: %+v %v", files, ok)
	}
	out := "2\t1\ta.txt\x001\t0\tb b.txt\x00-\t-\tbin.dat\x000\t0\tmode.sh\x00\x00" +
		"diff --git a/a.txt b/a.txt\n@@ -1 +1,2 @@\n-x\n+y\n+z\n" +
		"diff --git a/b b/b.txt\n@@ -0,0 +1 @@\n+diff --git not a header inside content?\n" +
		"diff --git a/bin.dat b/bin.dat\nBinary files a/bin.dat and b/bin.dat differ\n" +
		"diff --git a/mode.sh b/mode.sh\nold mode 100644\nnew mode 100755\n"
	files, ok := SplitNumstatPatch(out)
	if !ok || len(files) != 4 {
		t.Fatalf("files = %+v, ok = %v", files, ok)
	}
	if files[0].Path != "a.txt" || files[0].Added != 2 || files[0].Removed != 1 || files[0].Patch != "diff --git a/a.txt b/a.txt\n@@ -1 +1,2 @@\n-x\n+y\n+z\n" {
		t.Fatalf("first = %+v", files[0])
	}
	if files[1].Path != "b b.txt" || files[1].Added != 1 || files[1].Removed != 0 || !strings.Contains(files[1].Patch, "+diff --git not a header") {
		t.Fatalf("second = %+v", files[1])
	}
	if files[2].Path != "bin.dat" || files[2].Added != 0 || files[2].Removed != 0 || !strings.Contains(files[2].Patch, "Binary files") {
		t.Fatalf("binary = %+v", files[2])
	}
	if files[3].Path != "mode.sh" || files[3].Added != 0 || files[3].Removed != 0 || !strings.Contains(files[3].Patch, "new mode") {
		t.Fatalf("mode = %+v", files[3])
	}
	for _, bad := range []string{
		"1\t0\t\x00/dev/null\x00a.txt\x00\x00diff --git a/a.txt b/a.txt\n",
		"1\t0\ta.txt\x00\x00",
		"1\t0\ta.txt\x00\x001\t0\tb.txt\x00\x00diff --git a/a.txt b/a.txt\n",
		"1\tx\ta.txt\x00\x00diff --git a/a.txt b/a.txt\n",
		"1\t0\ta.txt\x00",
	} {
		if _, ok := SplitNumstatPatch(bad); ok {
			t.Fatalf("accepted %q", bad)
		}
	}
}
