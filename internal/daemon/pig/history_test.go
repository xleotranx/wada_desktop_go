package pig

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/Pi-in-Go/PiG/ai"
	"github.com/Pi-in-Go/PiG/durable"
	"wada-desktop-go/internal/protocol"
)

func seedHistory(t testing.TB, n int) *Runtime {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()
	sc := SeedConversation{ID: "history", Title: "History", Directory: t.TempDir()}
	for i := range n {
		sc.Messages = append(sc.Messages, SeedMessage{Role: "user", Text: fmt.Sprintf("question %d", i)}, SeedMessage{Role: "assistant", Text: "answer", Cost: 0.5})
	}
	if err := Seed(t.Context(), root, []SeedConversation{sc}); err != nil {
		t.Fatal(err)
	}
	rt, err := New(t.Context(), Options{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rt.Close() })
	return rt
}

func TestHistoryAcrossPagesAndAppends(t *testing.T) {
	rt := seedHistory(t, 270)
	e, c, release, err := rt.acquireConversation("history")
	defer release()
	if err != nil {
		t.Fatal(err)
	}
	read := func() projection {
		s, err := e.snapshot(t.Context(), c)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	a, b := read(), read()
	if a.epoch == "" || a.epoch != b.epoch || b.users != 270 || b.cost != 135 || len(b.messages) != 540 || b.messages[538].Text != "question 269" || &a.messages[0] != &b.messages[0] {
		t.Fatal("unchanged snapshot was rebuilt or incomplete")
	}
	_, err = c.conv.Commit(t.Context(), func(tx durable.Tx) (any, error) {
		return tx.AppendEntry(c.convID, durable.EntryDraft{Kind: "message", Model: []ai.Message{ai.UserMessage{Content: ai.UserText("next")}}})
	})
	if err != nil {
		t.Fatal(err)
	}
	next := read()
	if next.epoch != a.epoch || len(next.messages) != 541 || next.messages[540].Text != "next" || next.users != 271 {
		t.Fatal("incremental read did not extend the existing prefix")
	}
	e.history.forget(c)
	fresh := read()
	if fresh.epoch == a.epoch || !reflect.DeepEqual(fresh.messages, next.messages) {
		t.Fatal("cold replay differs from incremental read")
	}
}

func TestLateToolResultReplacesPublishedPrefix(t *testing.T) {
	entries := []durable.EntryRecord{}
	for i, m := range []SeedMessage{
		{Role: "user", Text: "prompt"},
		{Role: "assistant", ToolCalls: []SeedToolCall{{ID: "id", Name: "run"}}},
		{Role: "toolResult", ToolCallID: "id", ToolOutput: "done"},
	} {
		entries = append(entries, durable.EntryRecord{Id: durable.EntryId(i + 1), Model: []ai.Message{toAIMessage(m)}})
	}
	atts := map[string]attachment{"0": {Text: "original", Files: []protocol.File{{Name: "x"}}}}
	for i := range len(entries) + 1 {
		var cache historyCache
		h := cache.get(&conversation{})
		h.extend(entries[:i], atts)
		old := h.projection
		h.extend(entries[i:], atts)
		if i == 2 && (old.epoch == h.epoch || old.messages[1].Parts[0].Tool.Status != "running") {
			t.Fatal("published prefix mutated")
		}
		if len(h.messages) != 2 || h.messages[0].Text != "original" || h.messages[0].Files[0].Name != "x" || h.messages[1].Parts[0].Tool.Status != "completed" || h.messages[1].Parts[0].Tool.Output[0] != "done" {
			t.Fatalf("split %d: %+v", i, h.messages)
		}
	}
}

func BenchmarkHistoryRefresh(b *testing.B) {
	rt := seedHistory(b, 500)
	for _, cold := range []bool{true, false} {
		b.Run(fmt.Sprintf("cold=%v", cold), func(b *testing.B) {
			e, c, release, err := rt.acquireConversation("history")
			defer release()
			if err != nil {
				b.Fatal(err)
			}
			if _, err := e.snapshot(b.Context(), c); err != nil {
				b.Fatal(err)
			}
			for b.Loop() {
				if cold {
					e.history.forget(c)
				}
				snap, err := e.snapshot(b.Context(), c)
				if err != nil || len(snap.messages) != 1000 {
					b.Fatalf("%d messages, %v", len(snap.messages), err)
				}
			}
		})
	}
}
