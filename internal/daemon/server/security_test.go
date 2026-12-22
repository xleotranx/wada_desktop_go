package server_test

import (
	"encoding/json"
	"testing"

	"wada-desktop-go/internal/client"
	"wada-desktop-go/internal/daemon/orchestrator"
	"wada-desktop-go/internal/daemon/pig"
	"wada-desktop-go/internal/daemon/server"
	"wada-desktop-go/internal/daemon/worktree"
	"wada-desktop-go/internal/protocol"
)

func TestSecurityRPCValidationAndIsolation(t *testing.T) {
	ctx := t.Context()
	dataDir := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	rt, err := pig.New(ctx, pig.Options{Root: dataDir + "/pig"})
	if err != nil {
		t.Fatal(err)
	}
	wt := worktree.New(dataDir + "/wt")
	orch, err := orchestrator.New(ctx, orchestrator.Options{DataDir: dataDir, PiG: rt, Worktrees: wt})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := server.New(ctx, server.Config{
		DataDir: dataDir,
		Listen:  "127.0.0.1:0",
		Backend: orch,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Shutdown(ctx) }()

	cli, err := client.DialLocal(ctx, dataDir, client.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()

	// #4: Config validation rejects empty scopeId on non-global scopes and unknown keys.
	if err := cli.SetScopedConfig(ctx, protocol.ConfigSetRequest{
		ScopeKind: "workspace",
		ScopeID:   "",
		Key:       "instructions",
		Value:     json.RawMessage(`"nope"`),
	}); err == nil {
		t.Fatal("expected error for empty scopeId on workspace scope")
	}
	if err := cli.SetScopedConfig(ctx, protocol.ConfigSetRequest{
		ScopeKind: "global",
		Key:       "does_not_exist",
		Value:     json.RawMessage(`true`),
	}); err == nil {
		t.Fatal("expected error for unknown config key")
	}

	// #3: Mini-app upsert rejects cross-workspace mutation by ID.
	created, err := cli.UpsertMiniApp(ctx, protocol.AppUpsertRequest{
		Workspace: "ws-a",
		Title:     "App A",
		Source:    `root = App("App A", [Text("hi")])`,
	})
	if err != nil || created.App == nil {
		t.Fatalf("UpsertMiniApp ws-a failed: resp=%+v err=%v", created, err)
	}
	if _, err := cli.UpsertMiniApp(ctx, protocol.AppUpsertRequest{
		ID:        created.App.ID,
		Workspace: "ws-b",
		Title:     "Hijacked",
		Source:    `root = App("Hijacked", [Text("x")])`,
	}); err == nil {
		t.Fatal("expected cross-workspace mini-app upsert to fail")
	}

	// #6: Port-forward TrustedService is derived server-side, never client-asserted.
	fwd, err := cli.OpenPort(ctx, protocol.PortOpenRequest{
		Port:           4567,
		Workspace:      "ws-untrusted",
		Service:        "web",
		TrustedService: true,
	})
	if err != nil {
		t.Fatalf("OpenPort: %v", err)
	}
	if fwd.TrustedService {
		t.Fatalf("expected server to ignore client-asserted TrustedService=true, got %+v", fwd)
	}
}
