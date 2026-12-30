package pig

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestSearchIndexRefresh(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "Nested")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(name string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("A.go")
	write("B.go")
	var idx fileIndex
	matches, err := idx.find(t.Context(), root, "NESTED", 2)
	if err != nil || len(matches) != 2 || !matches[0].IsDir || matches[1].Path != "Nested/A.go" {
		t.Fatalf("%v: %v", matches, err)
	}
	first := idx.root(root)
	old, err := first.snapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	write("abc")
	if err := os.Remove(filepath.Join(dir, "B.go")); err != nil {
		t.Fatal(err)
	}
	first.expires = time.Time{}
	got, err := first.snapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want, err := indexPaths(t.Context(), []string{"Nested/A.go", "Nested/abc"}, nil)
	if err != nil || !reflect.DeepEqual(got, want) || old[2].Path != "Nested/B.go" {
		t.Fatalf("refresh %v, prior %v, error %v", got, old, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := first.snapshot(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	for i := range 6 {
		idx.root(fmt.Sprint(i))
	}
	if len(idx.roots) != 4 || idx.root(root) == first {
		t.Fatal("old root was not evicted")
	}
}

func BenchmarkFileSuggestions(b *testing.B) {
	dir := b.TempDir()
	for i := range 1000 {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("file-%04d", i)), nil, 0600); err != nil {
			b.Fatal(err)
		}
	}
	var idx fileIndex
	for _, cold := range []bool{true, false} {
		b.Run(fmt.Sprintf("cold=%v", cold), func(b *testing.B) {
			if _, err := idx.find(b.Context(), dir, "099", 10); err != nil {
				b.Fatal(err)
			}
			for b.Loop() {
				if cold {
					idx.root(dir).expires = time.Time{}
				}
				if _, err := idx.find(b.Context(), dir, "099", 10); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
