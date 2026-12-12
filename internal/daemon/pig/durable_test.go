package pig

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Pi-in-Go/PiG/ai"
	"wada-desktop-go/internal/protocol"
)

func TestPendingApprovalSurvivesRestart(t *testing.T) {
	for _, filename := range []string{"hello.txt", "file with spaces.txt", "dữ liệu.txt"} {
		t.Run(fmt.Sprint(filename), func(t *testing.T) { checkPendingApprovalSurvivesRestart(t, filename) })
	}
}

func checkPendingApprovalSurvivesRestart(t *testing.T, filename string) {
	t.Setenv("HOME", t.TempDir())
	root := filepath.Join(t.TempDir(), "pig")
	dir := t.TempDir()
	target := filepath.Join(dir, filename)
	if err := os.WriteFile(target, []byte("before\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	rt, err := New(t.Context(), Options{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	faux1 := ai.NewFauxProvider(ai.FauxConfig{ProviderID: "wada-test", Model: "test-model"})
	if err := rt.ModelRuntime().RegisterNativeProvider(faux1.Provider()); err != nil {
		t.Fatal(err)
	}

	s, err := rt.Create(t.Context(), protocol.CreateSessionRequest{
		Directory: dir,
		Title:     "Durable approval",
		Model:     protocol.ModelRef{Provider: "wada-test", ID: "test-model"},
	})
	if err != nil {
		t.Fatal(err)
	}

	faux1.SetResponses([]ai.FauxResponseStep{
		ai.FauxResponse{Content: []ai.FauxContentBlock{ai.FauxToolCall("write", map[string]any{"path": filename, "content": "after restart\n"}, nil)}, StopReason: "toolUse"},
	})
	if _, err := rt.Send(t.Context(), protocol.SendRequest{Session: s.ID, Text: "Update " + filename}); err != nil {
		t.Fatal(err)
	}

	apEv := waitFor(t, rt, s.ID, protocol.EventApprovalRequested)
	if apEv.Approval == nil || apEv.Approval.Action != "write" {
		t.Fatalf("unexpected approval event: %+v", apEv)
	}

	// Simulate daemon restart while the tool call is parked waiting for approval.
	if err := rt.Close(); err != nil {
		t.Fatal(err)
	}

	rt2, err := New(t.Context(), Options{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	defer rt2.Close()
	faux2 := ai.NewFauxProvider(ai.FauxConfig{ProviderID: "wada-test", Model: "test-model"})
	if err := rt2.ModelRuntime().RegisterNativeProvider(faux2.Provider()); err != nil {
		t.Fatal(err)
	}
	faux2.SetResponses([]ai.FauxResponseStep{
		ai.FauxResponse{Content: []ai.FauxContentBlock{ai.FauxText("Finished after restart.")}},
	})

	pending, err := rt2.PendingApprovals(t.Context())
	if err != nil || len(pending) != 1 || pending[0].ShownIn != s.ID || pending[0].Approval.ID != apEv.Approval.ID {
		t.Fatalf("pending approvals after restart = %+v, err=%v", pending, err)
	}

	if err := rt2.Reply(t.Context(), protocol.ReplyRequest{
		Session:  s.ID,
		Approval: apEv.Approval.ID,
		Decision: protocol.DecisionOnce,
	}); err != nil {
		t.Fatal(err)
	}

	deadline := time.After(10 * time.Second)
	for {
		select {
		case ev := <-rt2.Events():
			if ev.Session == s.ID && ev.Kind == protocol.EventTurnSucceeded {
				goto done
			}
			if ev.Session == s.ID && ev.Kind == protocol.EventTurnFailed {
				t.Fatalf("turn failed after restart: %s", ev.Error)
			}
		case <-deadline:
			t.Fatal("timed out waiting for resumed turn to succeed")
		}
	}
done:
	data, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "after restart") {
		t.Fatalf("file content = %q, want updated content", string(data))
	}
}

func TestSeedLoadsInRuntime(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := filepath.Join(t.TempDir(), "pig")
	dir := t.TempDir()
	err := Seed(t.Context(), root, []SeedConversation{{
		ID:        "seed-1",
		Title:     "Seeded chat",
		Directory: dir,
		UpdatedMs: time.Now().UnixMilli(),
		Provider:  "anthropic",
		Model:     "claude-sonnet-5-5",
		Mode:      modeAsk,
		Messages: []SeedMessage{
			{Role: "user", Text: "Hello seeded"},
			{Role: "assistant", Text: "Hi back", Provider: "anthropic", Model: "claude-sonnet-5-5", Cost: 0.01},
		},
	}})
	if err != nil {
		t.Fatal(err)
	}

	rt, err := New(t.Context(), Options{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()

	page, err := rt.Sessions(t.Context(), protocol.SessionQuery{})
	if err != nil || len(page.Sessions) != 1 || page.Sessions[0].ID != "seed-1" || page.Sessions[0].Title != "Seeded chat" {
		t.Fatalf("sessions = %+v, err=%v", page.Sessions, err)
	}
	msgs, err := rt.Messages(t.Context(), "seed-1")
	if err != nil || len(msgs) != 2 || msgs[0].Text != "Hello seeded" || len(msgs[1].Parts) != 1 || msgs[1].Parts[0].Text != "Hi back" {
		t.Fatalf("messages = %+v, err=%v", msgs, err)
	}
}

func TestBuiltinOrchestrationSkillsAndExpand(t *testing.T) {
	rt, _ := newTestRuntime(t)
	dir := t.TempDir()
	skills, err := rt.Skills(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]string{}
	for _, sk := range skills {
		found[sk.Name] = sk.ID
	}
	for _, want := range []string{"handoff", "committee", "advisor"} {
		id, ok := found[want]
		if !ok {
			t.Fatalf("missing built-in skill %q in %+v", want, skills)
		}
		expanded, err := rt.ExpandSkills(t.Context(), dir, []protocol.SkillRef{{ID: id}})
		if err != nil || !strings.Contains(expanded, "<skill name=") || !strings.Contains(expanded, "spawn_agent") {
			t.Fatalf("ExpandSkills(%s) = %q, err=%v", want, expanded, err)
		}
	}
}

func TestUnsignalledApprovalStaysPending(t *testing.T) {
	rt, _ := newTestRuntime(t)
	e, release, err := rt.acquire()
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	rec := pendingApprovalRecord{Session: "s", Key: "pending", Approval: protocol.Approval{ID: "a", Session: "s"}}
	if _, err := e.addPendingApproval(t.Context(), rec); err != nil {
		t.Fatal(err)
	}
	for _, decision := range []protocol.Decision{protocol.DecisionOnce, protocol.DecisionAlways, protocol.DecisionReject} {
		if err := rt.Reply(t.Context(), protocol.ReplyRequest{Session: "s", Approval: "a", Decision: decision}); err == nil {
			t.Fatal("signalled a nonexistent task")
		}
		state, ok, err := readBlob[approvalsState](t.Context(), e.harness, approvalsDoc)
		if err != nil || !ok || state.Pending["a"].Key != rec.Key {
			t.Fatalf("reply removed the record after %s: %v", decision, err)
		}
	}
	// Listing is a separate operation that prunes requests for vanished tasks.
	if pending, err := rt.PendingApprovals(t.Context()); err != nil || len(pending) != 0 {
		t.Fatalf("stale approvals: %+v, %v", pending, err)
	}
}
