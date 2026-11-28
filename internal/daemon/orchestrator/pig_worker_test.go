package orchestrator

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/ai"
	"wada-desktop-go/internal/daemon/pig"
	"wada-desktop-go/internal/daemon/worktree"
	"wada-desktop-go/internal/protocol"
)

func TestChiefSpawnsEmbeddedPiGWorkerAndReadsOutput(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := filepath.Join(t.TempDir(), "pig")
	dir := t.TempDir()

	var orch *Orchestrator
	pigRT, err := pig.New(t.Context(), pig.Options{
		Root: root,
		ChiefTools: func(getCtx func() pig.ChiefContext) []pig.Tool {
			return orch.ChiefTools(getCtx)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	faux := ai.NewFauxProvider(ai.FauxConfig{ProviderID: "wada-test", Model: "test-model"})
	if err := pigRT.ModelRuntime().RegisterNativeProvider(faux.Provider()); err != nil {
		t.Fatal(err)
	}

	orch, err = New(t.Context(), Options{
		DataDir:   t.TempDir(),
		PiG:       pigRT,
		Worktrees: worktree.New(t.TempDir()),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer orch.Close()

	parent, err := orch.Create(t.Context(), protocol.CreateSessionRequest{
		Directory: dir,
		Title:     "Chief",
		Model:     protocol.ModelRef{Provider: "wada-test", ID: "test-model"},
		Mode:      "full",
	})
	if err != nil {
		t.Fatal(err)
	}

	tools := orch.ChiefTools(func() pig.ChiefContext {
		return pig.ChiefContext{SessionID: parent.ID, Dir: dir, FullAccess: true}
	})
	callTool := func(name string, args map[string]any) any {
		t.Helper()
		raw, _ := json.Marshal(args)
		for _, tl := range tools {
			if tl.Name == name {
				res, err := tl.Execute(t.Context(), raw)
				if err != nil {
					t.Fatalf("tool %s failed: %v", name, err)
				}
				return res
			}
		}
		t.Fatalf("tool %s not found", name)
		return nil
	}

	spawned := callTool("spawn_agent", map[string]any{
		"provider": "pig",
		"name":     "researcher",
		"mode":     "full",
	}).(protocol.WorkerInfo)
	if spawned.Provider != "pig" || spawned.ParentSession != parent.ID {
		t.Fatalf("unexpected spawned worker: %+v", spawned)
	}

	listed := callTool("list_agents", map[string]any{}).([]protocol.WorkerInfo)
	if len(listed) != 1 || listed[0].ID != spawned.ID {
		t.Fatalf("list_agents = %+v", listed)
	}

	faux.SetResponses([]ai.FauxResponseStep{
		ai.FauxResponse{Content: []ai.FauxContentBlock{ai.FauxText("Root cause: missing nil check in handler.")}},
	})
	callTool("send_agent", map[string]any{
		"worker_id": spawned.ID,
		"prompt":    "Investigate the bug",
	})
	waited := callTool("wait_agent", map[string]any{
		"worker_ids":      []string{spawned.ID},
		"timeout_seconds": 10,
	}).([]protocol.WorkerInfo)
	if len(waited) != 1 || waited[0].Status != protocol.WorkerCompleted {
		t.Fatalf("wait_agent = %+v", waited)
	}

	out := callTool("read_agent_output", map[string]any{
		"worker_id": spawned.ID,
	}).(map[string]any)
	text, _ := out["output"].(string)
	if !strings.Contains(text, "missing nil check") {
		t.Fatalf("read_agent_output = %+v", out)
	}
}
