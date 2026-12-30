package search

import (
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
