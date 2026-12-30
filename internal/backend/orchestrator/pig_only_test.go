package orchestrator

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Pi-in-Go/PiG/ai"
	"wada-desktop-go/internal/backend/dto"
	"wada-desktop-go/internal/backend/pig"
	"wada-desktop-go/internal/backend/worktree"
)

func TestOrchestratorIsPiGOnly(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	pigRT, err := pig.New(t.Context(), pig.Options{Root: filepath.Join(t.TempDir(), "pig")})
	if err != nil {
		t.Fatal(err)
	}
	faux := ai.NewFauxProvider(ai.FauxConfig{ProviderID: "wada-test", Model: "test-model"})
	if err := pigRT.ModelRuntime().RegisterNativeProvider(faux.Provider()); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	dataDir := t.TempDir()
	orch, err := New(t.Context(), Options{DataDir: dataDir, PiG: pigRT, Worktrees: worktree.New(t.TempDir())})
	if err != nil {
		t.Fatal(err)
	}
	defer orch.Close()

	parent, err := orch.Create(t.Context(), dto.CreateSessionRequest{
		Directory: dir,
		Title:     "Chief",
		Model:     dto.ModelRef{Provider: "wada-test", ID: "test-model"},
		Mode:      "ask",
	})
	if err != nil {
		t.Fatal(err)
	}

	var spawnTool pig.Tool
	for _, tool := range orch.ChiefTools(func() pig.ChiefContext {
		return pig.ChiefContext{SessionID: parent.ID, Dir: dir}
	}) {
		if tool.Name == "list_providers" {
			t.Fatal("list_providers tool still exists")
		}
		if tool.Name == "spawn_agent" {
			spawnTool = tool
		}
	}
	if spawnTool.Name == "" {
		t.Fatal("spawn_agent tool missing")
	}

	raw, err := spawnTool.Execute(t.Context(), []byte(`{"name":"x"}`))
	if err != nil {
		t.Fatal(err)
	}
	if spawned := raw.(dto.WorkerInfo); spawned.ParentSession != parent.ID {
		t.Fatalf("spawn_agent = %+v, want a PiG child", spawned)
	}

	if err := os.WriteFile(filepath.Join(dataDir, "agents.json"),
		[]byte(`{"reviewer":{"instructions":"Review carefully."}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := orch.Create(t.Context(), dto.CreateSessionRequest{Directory: dir, Profile: "reviewer"}); err != nil {
		t.Fatalf("Create rejected a PiG profile: %v", err)
	}
	if _, err := spawnTool.Execute(t.Context(), []byte(`{"name":"y","profile":"reviewer"}`)); err != nil {
		t.Fatal(err)
	}
}
