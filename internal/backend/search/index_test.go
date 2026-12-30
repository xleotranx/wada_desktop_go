package search

import (
	"fmt"
	"strings"
	"testing"
)

func TestSearchIndexReplaceQuerySanitizeAndDelete(t *testing.T) {
	ctx := t.Context()
	idx, err := Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer idx.Close()

	if err := idx.ReplaceSession(ctx, "s1", []Entry{
		{SessionID: "s1", Workspace: "w1", Title: "Auth refactor", EntryID: "e1", Role: "user", Timestamp: 1, Body: "Let's fix the oauth-refresh token race condition."},
		{SessionID: "s1", Workspace: "w1", Title: "Auth refactor", EntryID: "e2", Role: "assistant", Timestamp: 2, Body: "I updated internal/auth/token.go to serialize refresh calls."},
	}); err != nil {
		t.Fatal(err)
	}
	if err := idx.ReplaceSession(ctx, "s2", []Entry{
		{SessionID: "s2", Workspace: "w2", Title: "UI polish", EntryID: "e1", Role: "user", Timestamp: 3, Body: "Adjust sidebar padding."},
	}); err != nil {
		t.Fatal(err)
	}

	// Punctuation / FTS5 operators must never cause syntax errors.
	hits, err := idx.Search(ctx, Query{Text: `oauth-refresh (token): "race"* OR NOT`})
	if err != nil {
		t.Fatalf("search error: %v", err)
	}
	if len(hits) != 1 || hits[0].SessionID != "s1" || hits[0].EntryID != "e1" {
		t.Fatalf("hits = %+v, want s1/e1", hits)
	}
	if !strings.Contains(strings.ToLower(hits[0].Snippet), "oauth") {
		t.Fatalf("snippet = %q, want oauth highlight", hits[0].Snippet)
	}

	// Workspace scoping.
	wsHits, err := idx.Search(ctx, Query{Text: "token", Workspace: "w2"})
	if err != nil || len(wsHits) != 0 {
		t.Fatalf("scoped hits = %+v, err = %v", wsHits, err)
	}

	// Session purge.
	if err := idx.DeleteSession(ctx, "s1"); err != nil {
		t.Fatal(err)
	}
	after, err := idx.Search(ctx, Query{Text: "token"})
	if err != nil || len(after) != 0 {
		t.Fatalf("after delete hits = %+v, err = %v", after, err)
	}
}

func TestReplaceSessionUpdatesOnlyChangedEntries(t *testing.T) {
	ctx := t.Context()
	idx, err := Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer idx.Close()

	first := []Entry{
		{SessionID: "s1", Workspace: "w1", EntryID: "e1", Role: "user", Body: "alpha original"},
		{SessionID: "s1", Workspace: "w1", EntryID: "e1", Role: "assistant", Body: "beta old"},
		{SessionID: "s1", Workspace: "w1", EntryID: "e2", Role: "user", Body: "gamma removed"},
	}
	if err := idx.ReplaceSession(ctx, "s1", first); err != nil {
		t.Fatal(err)
	}
	if err := idx.ReplaceSession(ctx, "s1", first); err != nil {
		t.Fatal(err)
	}
	second := []Entry{
		first[0],
		{SessionID: "s1", Workspace: "w1", EntryID: "e1", Role: "assistant", Body: "beta changed now"},
		{SessionID: "s1", Workspace: "w1", EntryID: "e3", Role: "user", Body: "delta new"},
	}
	if err := idx.ReplaceSession(ctx, "s1", second); err != nil {
		t.Fatal(err)
	}
	for text, want := range map[string]int{"alpha": 1, "changed": 1, "delta": 1, "beta": 1, "gamma": 0, "old": 0} {
		hits, err := idx.Search(ctx, Query{Text: text})
		if err != nil || len(hits) != want {
			t.Fatalf("%q: hits = %+v, err = %v, want %d", text, hits, err, want)
		}
	}
	var ftsRows, indexRows int
	if err := idx.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM entries_fts WHERE session_id = 's1'`).Scan(&ftsRows); err != nil {
		t.Fatal(err)
	}
	if err := idx.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM entries_index WHERE session_id = 's1'`).Scan(&indexRows); err != nil {
		t.Fatal(err)
	}
	if ftsRows != len(second) || indexRows != len(second) {
		t.Fatalf("rows = fts %d index %d, want %d", ftsRows, indexRows, len(second))
	}
}

func BenchmarkReplaceSession(b *testing.B) {
	idx, err := Open(b.Context(), b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	defer idx.Close()
	entriesFor := func(session string, n int) []Entry {
		out := make([]Entry, n)
		for i := range n {
			out[i] = Entry{
				SessionID: session, Workspace: "w1", Title: "Title " + session,
				EntryID: fmt.Sprint(i), Role: "assistant", Timestamp: int64(i),
				Body: strings.Repeat("the quick brown fox jumps over the lazy dog session "+session+" ", 8),
			}
		}
		return out
	}
	for s := range 50 {
		session := fmt.Sprint("s", s)
		if err := idx.ReplaceSession(b.Context(), session, entriesFor(session, 100)); err != nil {
			b.Fatal(err)
		}
	}
	hot := entriesFor("hot", 200)
	if err := idx.ReplaceSession(b.Context(), "hot", hot); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for b.Loop() {
		if err := idx.ReplaceSession(b.Context(), "hot", hot); err != nil {
			b.Fatal(err)
		}
	}
}
