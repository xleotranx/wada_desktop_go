package host

import (
	"context"

	"wada-desktop-go/internal/backend/config"
	"wada-desktop-go/internal/backend/dto"
	"wada-desktop-go/internal/backend/store"
)

// EffectiveConfig resolves the config cascade for the requested scopes.
func (h *Backend) EffectiveConfig(ctx context.Context, req dto.ConfigScopeRequest) (dto.EffectiveConfig, error) {
	chain := config.Scopes{Project: req.Project, Workspace: req.Workspace, Session: req.Session}
	if chain.Workspace != "" && chain.Project == "" {
		if w, ok := h.workspaces.Workspace(chain.Workspace); ok {
			chain.Project = w.Project
		}
	}
	eff, err := h.config.Effective(ctx, chain)
	if err != nil {
		return dto.EffectiveConfig{}, err
	}
	return dto.EffectiveConfig{
		Instructions:  eff.Instructions,
		ModelDefault:  eff.ModelDefault,
		ModeDefault:   eff.ModeDefault,
		ToolPolicy:    eff.ToolPolicy,
		DisabledTools: eff.DisabledTools,
		Codemode:      eff.Codemode,
		Provenance:    eff.Provenance,
	}, nil
}

// SetScopedConfig validates and stores one config entry.
func (h *Backend) SetScopedConfig(ctx context.Context, req dto.ConfigSetRequest) error {
	mode := req.Mode
	if mode == "" {
		mode = config.ModeOverride
	}
	if err := config.ValidateSet(req.ScopeKind, req.ScopeID, req.Key, mode, req.Value); err != nil {
		return err
	}
	val := "null"
	if len(req.Value) > 0 {
		val = string(req.Value)
	}
	return h.config.Set(ctx, store.ScopedConfigRow{
		ScopeKind: req.ScopeKind,
		ScopeID:   req.ScopeID,
		Key:       req.Key,
		Mode:      mode,
		ValueJSON: val,
	})
}

// ClearScopedConfig validates and removes one config entry.
func (h *Backend) ClearScopedConfig(ctx context.Context, req dto.ConfigClearRequest) error {
	if err := config.ValidateClear(req.ScopeKind, req.ScopeID, req.Key); err != nil {
		return err
	}
	return h.config.Clear(ctx, req.ScopeKind, req.ScopeID, req.Key)
}
