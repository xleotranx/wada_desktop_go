package server

import (
	"context"
	"encoding/json"

	"wada-desktop-go/internal/daemon/config"
	"wada-desktop-go/internal/daemon/store"
	"wada-desktop-go/internal/protocol"
)

func (s *Server) handleConfig(ctx context.Context, method string, payload json.RawMessage) (any, *protocol.RPCError, bool) {
	if s.config == nil {
		return nil, nil, false
	}
	switch method {
	case protocol.MethodConfigEffective:
		var req protocol.ConfigScopeRequest
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &req); err != nil {
				return nil, invalidErr(err), true
			}
		}
		chain := config.Scopes{Project: req.Project, Workspace: req.Workspace, Session: req.Session}
		if chain.Workspace != "" && chain.Project == "" && s.workspaces != nil {
			if w, ok := s.workspaces.Workspace(chain.Workspace); ok {
				chain.Project = w.Project
			}
		}
		eff, err := s.config.Effective(ctx, chain)
		if err != nil {
			return nil, backendErr(err), true
		}
		return eff, nil, true

	case protocol.MethodConfigSet:
		var req protocol.ConfigSetRequest
		if err := json.Unmarshal(payload, &req); err != nil {
			return nil, invalidErr(err), true
		}
		mode := req.Mode
		if mode == "" {
			mode = config.ModeOverride
		}
		if err := config.ValidateSet(req.ScopeKind, req.ScopeID, req.Key, mode, req.Value); err != nil {
			return nil, invalidErr(err), true
		}
		val := "null"
		if len(req.Value) > 0 {
			val = string(req.Value)
		}
		if err := s.config.Set(ctx, store.ScopedConfigRow{
			ScopeKind: req.ScopeKind,
			ScopeID:   req.ScopeID,
			Key:       req.Key,
			Mode:      mode,
			ValueJSON: val,
		}); err != nil {
			return nil, backendErr(err), true
		}
		return map[string]bool{"ok": true}, nil, true

	case protocol.MethodConfigClear:
		var req protocol.ConfigClearRequest
		if err := json.Unmarshal(payload, &req); err != nil {
			return nil, invalidErr(err), true
		}
		if err := config.ValidateClear(req.ScopeKind, req.ScopeID, req.Key); err != nil {
			return nil, invalidErr(err), true
		}
		if err := s.config.Clear(ctx, req.ScopeKind, req.ScopeID, req.Key); err != nil {
			return nil, backendErr(err), true
		}
		return map[string]bool{"ok": true}, nil, true
	}
	return nil, nil, false
}

func (s *Server) configProvenanceFor(ctx context.Context, sessionID, dir string) []protocol.ConfigProvenance {
	if s.config == nil {
		return nil
	}
	chain := config.Scopes{Session: sessionID}
	if dir != "" && s.workspaces != nil {
		if w, ok := s.workspaces.At(dir); ok {
			chain.Workspace = w.ID
			chain.Project = w.Project
		}
	}
	eff, err := s.config.Effective(ctx, chain)
	if err != nil {
		return nil
	}
	return eff.Provenance
}
