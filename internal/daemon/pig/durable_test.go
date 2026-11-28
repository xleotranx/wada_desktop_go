package pig

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/ai"
	"wada-desktop-go/internal/protocol"
)

func TestPendingApprovalSurvivesRestart(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := filepath.Join(t.TempDir(), "pig")
	dir := t.TempDir()
	target := filepath.Join(dir, "hello.txt")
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
		ai.FauxResponse{Content: []ai.FauxContentBlock{ai.FauxToolCall("write", map[string]any{"path": "hello.txt", "content": "after restart\n"}, nil)}, StopReason: "toolUse"},
	})
	if _, err := rt.Send(t.Context(), protocol.SendRequest{Session: s.ID, Text: "Update hello.txt"}); err != nil {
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
