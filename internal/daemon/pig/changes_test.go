package pig

import "testing"

func TestFileDiffCountsLinesThatLookLikeHeaders(t *testing.T) {
	before := []byte("-- old comment\n-- kept\nselect 1;\n")
	after := []byte("-- kept\n++ counter\nselect 1;\n")
	_, added, removed, err := fileDiff(t.Context(), "q.sql", before, after)
	if err != nil {
		t.Fatal(err)
	}
	if added != 1 || removed != 1 {
		t.Fatalf("counts = +%d -%d, want +1 -1", added, removed)
	}
}
