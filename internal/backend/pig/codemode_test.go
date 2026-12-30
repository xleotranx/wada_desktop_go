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
	"wada-desktop-go/internal/backend/dto"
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
				Name:        "list_profiles",
				Description: "Returns test pong.",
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

	s, err := rt.Create(t.Context(), dto.CreateSessionRequest{
		Directory: dir,
		Title:     "Codemode read",
		Model:     dto.ModelRef{Provider: "wada-test", ID: "test-model"},
	})
	if err != nil {
		t.Fatal(err)
	}

	script := `
		const content = await tools.read({ path: "note.txt" });
		const chief = await tools.list_profiles({});
		return { content: String(content).trim(), chief };
	`
	faux.SetResponses([]ai.FauxResponseStep{
		ai.FauxResponse{Content: []ai.FauxContentBlock{ai.FauxToolCall("codemode", map[string]any{"code": script}, nil)}, StopReason: "toolUse"},
		ai.FauxResponse{Content: []ai.FauxContentBlock{ai.FauxText("Done.")}},
	})
	if _, err := rt.Send(t.Context(), dto.SendRequest{Session: s.ID, Text: "Run script"}); err != nil {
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
			if ev.Kind == dto.EventApprovalRequested {
				t.Fatalf("unexpected approval request for read-only codemode script: %+v", ev.Approval)
			}
			if ev.Kind == dto.EventToolFinished && ev.Tool != nil && ev.Tool.Name == "codemode" {
				toolOut = strings.Join(ev.Tool.Output, "\n")
			}
			if ev.Kind == dto.EventTurnFailed {
				t.Fatalf("turn failed: %s", ev.Error)
			}
			if ev.Kind == dto.EventTurnSucceeded {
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

	s, err := rt.Create(t.Context(), dto.CreateSessionRequest{
		Directory: dir,
		Title:     "Codemode approval",
		Model:     dto.ModelRef{Provider: "wada-test", ID: "test-model"},
	})
	if err != nil {
		t.Fatal(err)
	}

	script := `await tools.write({ path: "out.txt", content: "approved via codemode\n" }); return "wrote";`
	faux.SetResponses([]ai.FauxResponseStep{
		ai.FauxResponse{Content: []ai.FauxContentBlock{ai.FauxToolCall("codemode", map[string]any{"code": script}, nil)}, StopReason: "toolUse"},
		ai.FauxResponse{Content: []ai.FauxContentBlock{ai.FauxText("Finished.")}},
	})
	if _, err := rt.Send(t.Context(), dto.SendRequest{Session: s.ID, Text: "Write via codemode"}); err != nil {
		t.Fatal(err)
	}

	apEv := waitFor(t, rt, s.ID, dto.EventApprovalRequested)
	if apEv.Approval == nil || apEv.Approval.Action != "write" {
		t.Fatalf("expected nested write approval, got %+v", apEv)
	}

	if err := rt.Reply(t.Context(), dto.ReplyRequest{
		Session:  s.ID,
		Approval: apEv.Approval.ID,
		Decision: dto.DecisionOnce,
	}); err != nil {
		t.Fatal(err)
	}

	waitFor(t, rt, s.ID, dto.EventTurnSucceeded)
	data, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(data)) != "approved via codemode" {
		t.Fatalf("file content = %q, want approved via codemode", string(data))
	}
}
