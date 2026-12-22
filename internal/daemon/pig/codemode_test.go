package pig

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Pi-in-Go/PiG/ai"
	"wada-desktop-go/internal/protocol"
)

func TestCodemodeRunsNestedReadAndChiefTool(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := filepath.Join(t.TempDir(), "pig")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "note.txt"), []byte("hello codemode\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	rt, err := New(t.Context(), Options{
		Root: root,
		ChiefTools: func(func() ChiefContext) []Tool {
			return []Tool{{
				Name:        "list_providers",
				Description: "Returns test providers.",
				Parameters:  map[string]any{"type": "object", "properties": map[string]any{}},
				Execute: func(context.Context, json.RawMessage) (any, error) {
					return map[string]any{"pong": true}, nil
				},
			}}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()

	faux := ai.NewFauxProvider(ai.FauxConfig{ProviderID: "wada-test", Model: "test-model"})
	if err := rt.ModelRuntime().RegisterNativeProvider(faux.Provider()); err != nil {
		t.Fatal(err)
	}

	s, err := rt.Create(t.Context(), protocol.CreateSessionRequest{
		Directory: dir,
		Title:     "Codemode read",
		Model:     protocol.ModelRef{Provider: "wada-test", ID: "test-model"},
	})
	if err != nil {
		t.Fatal(err)
	}

	script := `
		const content = await tools.read({ path: "note.txt" });
		const chief = await tools.list_providers({});
		return { content: String(content).trim(), chief };
	`
	faux.SetResponses([]ai.FauxResponseStep{
		ai.FauxResponse{Content: []ai.FauxContentBlock{ai.FauxToolCall("codemode", map[string]any{"code": script}, nil)}, StopReason: "toolUse"},
		ai.FauxResponse{Content: []ai.FauxContentBlock{ai.FauxText("Done.")}},
	})
	if _, err := rt.Send(t.Context(), protocol.SendRequest{Session: s.ID, Text: "Run script"}); err != nil {
		t.Fatal(err)
	}

	var toolOut string
	deadline := time.After(30 * time.Second)
	for {
		select {
		case ev := <-rt.Events():
			if ev.Session != s.ID {
				continue
			}
			if ev.Kind == protocol.EventApprovalRequested {
				t.Fatalf("unexpected approval request for read-only codemode script: %+v", ev.Approval)
			}
			if ev.Kind == protocol.EventToolFinished && ev.Tool != nil && ev.Tool.Name == "codemode" {
				toolOut = strings.Join(ev.Tool.Output, "\n")
			}
			if ev.Kind == protocol.EventTurnFailed {
				t.Fatalf("turn failed: %s", ev.Error)
			}
			if ev.Kind == protocol.EventTurnSucceeded {
				if !strings.Contains(toolOut, "hello codemode") || !strings.Contains(toolOut, "pong") {
					t.Fatalf("codemode output = %q, want both file content and chief pong", toolOut)
				}
				return
			}
		case <-deadline:
			t.Fatal("timed out waiting for codemode turn")
		}
	}
}

func TestCodemodeGatesNestedWriteApproval(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := filepath.Join(t.TempDir(), "pig")
	dir := t.TempDir()
	target := filepath.Join(dir, "out.txt")

	rt, err := New(t.Context(), Options{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()

	faux := ai.NewFauxProvider(ai.FauxConfig{ProviderID: "wada-test", Model: "test-model"})
	if err := rt.ModelRuntime().RegisterNativeProvider(faux.Provider()); err != nil {
		t.Fatal(err)
	}

	s, err := rt.Create(t.Context(), protocol.CreateSessionRequest{
		Directory: dir,
		Title:     "Codemode approval",
		Model:     protocol.ModelRef{Provider: "wada-test", ID: "test-model"},
	})
	if err != nil {
		t.Fatal(err)
	}

	script := `await tools.write({ path: "out.txt", content: "approved via codemode\n" }); return "wrote";`
	faux.SetResponses([]ai.FauxResponseStep{
		ai.FauxResponse{Content: []ai.FauxContentBlock{ai.FauxToolCall("codemode", map[string]any{"code": script}, nil)}, StopReason: "toolUse"},
		ai.FauxResponse{Content: []ai.FauxContentBlock{ai.FauxText("Finished.")}},
	})
	if _, err := rt.Send(t.Context(), protocol.SendRequest{Session: s.ID, Text: "Write via codemode"}); err != nil {
		t.Fatal(err)
	}

	apEv := waitFor(t, rt, s.ID, protocol.EventApprovalRequested)
	if apEv.Approval == nil || apEv.Approval.Action != "write" {
		t.Fatalf("expected nested write approval, got %+v", apEv)
	}

	if err := rt.Reply(t.Context(), protocol.ReplyRequest{
		Session:  s.ID,
		Approval: apEv.Approval.ID,
		Decision: protocol.DecisionOnce,
	}); err != nil {
		t.Fatal(err)
	}

	waitFor(t, rt, s.ID, protocol.EventTurnSucceeded)
	data, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(data)) != "approved via codemode" {
		t.Fatalf("file content = %q, want approved via codemode", string(data))
	}
}
