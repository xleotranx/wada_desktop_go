package pig

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Pi-in-Go/PiG/ai"
	"wada-desktop-go/internal/backend/dto"
)

func newTestRuntime(t *testing.T) (*Runtime, *ai.FauxProviderHandle) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	rt, err := New(t.Context(), Options{Root: filepath.Join(t.TempDir(), "pig")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rt.Close() })
	faux := ai.NewFauxProvider(ai.FauxConfig{ProviderID: "wada-test", Model: "test-model"})
	if err := rt.ModelRuntime().RegisterNativeProvider(faux.Provider()); err != nil {
		t.Fatal(err)
	}
	return rt, faux
}

func TestHeadlessRuntimeApprovalAndChanges(t *testing.T) {
	rt, faux := newTestRuntime(t)
	dir := t.TempDir()
	target := filepath.Join(dir, "main.go")
	if err := os.WriteFile(target, []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	s, err := rt.Create(t.Context(), dto.CreateSessionRequest{
		Directory: dir,
		Title:     "Edit main",
		Model:     dto.ModelRef{Provider: "wada-test", ID: "test-model"},
	})
	if err != nil {
		t.Fatal(err)
	}

	faux.SetResponses([]ai.FauxResponseStep{
		ai.FauxResponse{Content: []ai.FauxContentBlock{ai.FauxToolCall("write", map[string]any{"path": "main.go", "content": "package main\n// headless\n"}, nil)}, StopReason: "toolUse"},
		ai.FauxResponse{Content: []ai.FauxContentBlock{ai.FauxText("Updated main.go.")}},
	})

	disp, err := rt.Send(t.Context(), dto.SendRequest{
		Session: s.ID,
		Text:    "Update main.go",
	})
	if err != nil || disp != dto.SendAccepted {
		t.Fatalf("send = %q, err = %v", disp, err)
	}

	deadline := time.After(10 * time.Second)
	var succeeded bool
	for !succeeded {
		select {
		case ev := <-rt.Events():
			if ev.Session != s.ID {
				continue
			}
			switch ev.Kind {
			case dto.EventApprovalRequested:
				// A client that missed the event finds the approval still pending.
				pending, err := rt.PendingApprovals(t.Context())
				if err != nil || len(pending) != 1 || pending[0].ShownIn != s.ID || pending[0].Approval.ID != ev.Approval.ID || pending[0].Approval.Action != "write" ||
					fmt.Sprint(ev.Approval.Resources, ev.Approval.Save) != "[main.go] [write main.go]" {
					t.Fatalf("pending approvals = %+v, err = %v", pending, err)
				}
				if err := rt.Reply(t.Context(), dto.ReplyRequest{
					Session:  s.ID,
					Approval: ev.Approval.ID,
					Decision: dto.DecisionOnce,
				}); err != nil {
					t.Fatal(err)
				}
			case dto.EventTurnSucceeded:
				succeeded = true
			case dto.EventTurnFailed:
				t.Fatalf("turn failed: %s", ev.Error)
			case dto.EventTextStarted, dto.EventTextDelta, dto.EventTextEnded,
				dto.EventToolStarted, dto.EventToolCalled, dto.EventToolFinished,
				dto.EventInteractionRequested, dto.EventTurnStarted, dto.EventTurnInterrupted,
				dto.EventModelChanged, dto.EventSessionRenamed, dto.EventSessionDeleted,
				dto.EventModelsChanged, dto.EventProviderAuth, dto.EventWorkerUpdated,
				dto.EventTerminalUpdated, dto.EventWorkspaceUpdated, dto.EventScheduleUpdated,
				dto.EventAppUpdated, dto.EventAppOpen, dto.EventPortsChanged:
			}
		case <-deadline:
			t.Fatal("timed out waiting for turn completion")
		}
	}

	if pending, err := rt.PendingApprovals(t.Context()); err != nil || len(pending) != 0 {
		t.Fatalf("pending approvals after the reply = %+v, err = %v", pending, err)
	}

	changes, err := rt.Changes(t.Context(), s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) != 1 || changes[0].Path != "main.go" || !strings.Contains(changes[0].Patch, "+// headless") {
		t.Fatalf("changes = %+v", changes)
	}

	// Ensure cancellation & clean Close.
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	_ = ctx
	if err := rt.Close(); err != nil {
		t.Fatal(err)
	}
}
