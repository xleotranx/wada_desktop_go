package config

import (
	"encoding/json"
	"slices"
	"testing"

	"wada-desktop-go/internal/backend/store"
)

func TestResolveCascadeOverrideAppendDisable(t *testing.T) {
	rows := []store.ScopedConfigRow{
		{ScopeKind: ScopeGlobal, Key: KeyInstructions, Mode: ModeOverride, ValueJSON: `"Base rules."`},
		{ScopeKind: ScopeProject, ScopeID: "p1", Key: KeyInstructions, Mode: ModeAppend, ValueJSON: `"Project Go rules."`},
		{ScopeKind: ScopeWorkspace, ScopeID: "w1", Key: KeyInstructions, Mode: ModeAppend, ValueJSON: `"WS focus."`},
		{ScopeKind: ScopeGlobal, Key: KeyDisabledTools, Mode: ModeOverride, ValueJSON: `["bash"]`},
		{ScopeKind: ScopeProject, ScopeID: "p1", Key: KeyDisabledTools, Mode: ModeAppend, ValueJSON: `["fetch"]`},
		{ScopeKind: ScopeSession, ScopeID: "s1", Key: KeyDisabledTools, Mode: ModeDisable, ValueJSON: `null`},
		{ScopeKind: ScopeGlobal, Key: KeyModeDefault, Mode: ModeOverride, ValueJSON: `"ask"`},
		{ScopeKind: ScopeWorkspace, ScopeID: "w1", Key: KeyModeDefault, Mode: ModeOverride, ValueJSON: `"full"`},
	}

	eff := Resolve(rows, Scopes{Project: "p1", Workspace: "w1", Session: "s1"})
	wantInstr := "Base rules.\n\nProject Go rules.\n\nWS focus."
	if eff.Instructions != wantInstr {
		t.Fatalf("Instructions = %q, want %q", eff.Instructions, wantInstr)
	}
	if eff.ModeDefault != "full" {
		t.Fatalf("ModeDefault = %q, want full", eff.ModeDefault)
	}
	if len(eff.DisabledTools) != 0 {
		t.Fatalf("DisabledTools = %v, want empty after session disable", eff.DisabledTools)
	}

	// Different session inherits project + global disabled tools.
	eff2 := Resolve(rows, Scopes{Project: "p1", Workspace: "w1", Session: "s2"})
	if !slices.Equal(eff2.DisabledTools, []string{"bash", "fetch"}) {
		t.Fatalf("eff2.DisabledTools = %v, want [bash fetch]", eff2.DisabledTools)
	}
}

func TestValidateSetAndClear(t *testing.T) {
	if err := ValidateSet(ScopeGlobal, "", KeyInstructions, ModeOverride, json.RawMessage(`"hi"`)); err != nil {
		t.Fatalf("valid global set failed: %v", err)
	}
	if err := ValidateSet(ScopeGlobal, "p1", KeyInstructions, ModeOverride, json.RawMessage(`"hi"`)); err == nil {
		t.Fatal("expected error for non-empty scopeId on global scope")
	}
	if err := ValidateSet(ScopeProject, "", KeyInstructions, ModeOverride, json.RawMessage(`"hi"`)); err == nil {
		t.Fatal("expected error for empty scopeId on project scope")
	}
	if err := ValidateSet(ScopeWorkspace, "w1", "bogus_key", ModeOverride, json.RawMessage(`"hi"`)); err == nil {
		t.Fatal("expected error for unknown key")
	}
	if err := ValidateSet(ScopeWorkspace, "w1", KeyCodemode, ModeAppend, json.RawMessage(`true`)); err == nil {
		t.Fatal("expected error for unsupported append mode on codemode")
	}
	if err := ValidateSet(ScopeWorkspace, "w1", KeyCodemode, ModeOverride, json.RawMessage(`"yes"`)); err == nil {
		t.Fatal("expected error for wrong JSON type on codemode")
	}
	if err := ValidateSet(ScopeWorkspace, "w1", KeyModeDefault, ModeOverride, json.RawMessage(`"yolo"`)); err == nil {
		t.Fatal("expected error for invalid mode_default value")
	}
	if err := ValidateSet(ScopeWorkspace, "w1", KeyDisabledTools, ModeDisable, nil); err != nil {
		t.Fatalf("disable mode without value should succeed: %v", err)
	}
	if err := ValidateClear(ScopeProject, "", KeyInstructions); err == nil {
		t.Fatal("expected ValidateClear error for empty project scopeId")
	}
	if err := ValidateClear(ScopeProject, "p1", "unknown"); err == nil {
		t.Fatal("expected ValidateClear error for unknown key")
	}
}

func TestServiceEffectiveReflectsWrites(t *testing.T) {
	ctx := t.Context()
	st, err := store.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	s := NewService(st)
	chain := Scopes{Project: "p1", Workspace: "w1", Session: "s1"}
	if eff, err := s.Effective(ctx, chain); err != nil || eff.ModeDefault != "" {
		t.Fatalf("initial = %+v, %v", eff, err)
	}
	if err := s.Set(ctx, store.ScopedConfigRow{ScopeKind: ScopeGlobal, Key: KeyModeDefault, Mode: ModeOverride, ValueJSON: `"ask"`}); err != nil {
		t.Fatal(err)
	}
	if eff, err := s.Effective(ctx, chain); err != nil || eff.ModeDefault != "ask" {
		t.Fatalf("after set = %+v, %v", eff, err)
	}
	if err := s.Set(ctx, store.ScopedConfigRow{ScopeKind: ScopeWorkspace, ScopeID: "w1", Key: KeyModeDefault, Mode: ModeOverride, ValueJSON: `"full"`}); err != nil {
		t.Fatal(err)
	}
	if eff, err := s.Effective(ctx, chain); err != nil || eff.ModeDefault != "full" {
		t.Fatalf("after second set = %+v, %v", eff, err)
	}
	if err := s.Clear(ctx, ScopeWorkspace, "w1", KeyModeDefault); err != nil {
		t.Fatal(err)
	}
	if eff, err := s.Effective(ctx, chain); err != nil || eff.ModeDefault != "ask" {
		t.Fatalf("after clear = %+v, %v", eff, err)
	}
}
