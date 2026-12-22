// Package config resolves Wada's 4-level scoped configuration cascade:
// global -> project -> workspace -> session, supporting override, append, and
// disable semantics with per-key provenance.
package config

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"wada-desktop-go/internal/daemon/store"
	"wada-desktop-go/internal/protocol"
)

const (
	ScopeGlobal    = "global"
	ScopeProject   = "project"
	ScopeWorkspace = "workspace"
	ScopeSession   = "session"

	ModeOverride = "override"
	ModeAppend   = "append"
	ModeDisable  = "disable"

	KeyInstructions  = "instructions"
	KeyModelDefault  = "model_default"
	KeyModeDefault   = "mode_default"
	KeyToolPolicy    = "tool_policy"
	KeyMCPServers    = "mcp_servers"
	KeyDisabledTools = "disabled_tools"
	KeyCodemode      = "codemode"
)

// Scopes is the lookup chain ordered from broadest to narrowest.
type Scopes struct {
	Project   string
	Workspace string
	Session   string
}

// MCPServer declares a user-configured HTTP MCP server.
type MCPServer struct {
	Name  string `json:"name"`
	URL   string `json:"url"`
	Token string `json:"token,omitempty"`
}

// Effective is the resolved configuration for one scope chain.
type Effective struct {
	Instructions  string                     `json:"instructions,omitempty"`
	ModelDefault  protocol.ModelRef          `json:"modelDefault"`
	ModeDefault   string                     `json:"modeDefault,omitempty"`
	ToolPolicy    *protocol.ToolPolicy       `json:"toolPolicy,omitempty"`
	MCPServers    []MCPServer                `json:"mcpServers,omitempty"`
	DisabledTools []string                   `json:"disabledTools,omitempty"`
	Codemode      *bool                      `json:"codemode,omitempty"`
	Provenance    []protocol.ConfigProvenance `json:"provenance,omitempty"`
}

// Resolve evaluates rows along global -> project -> workspace -> session.
func Resolve(rows []store.ScopedConfigRow, chain Scopes) Effective {
	order := []struct{ kind, id string }{
		{ScopeGlobal, ""},
		{ScopeProject, chain.Project},
		{ScopeWorkspace, chain.Workspace},
		{ScopeSession, chain.Session},
	}
	var out Effective
	prov := map[string]protocol.ConfigProvenance{}
	record := func(key, kind, id, mode, summary string) {
		prov[key] = protocol.ConfigProvenance{
			Key: key, ScopeKind: kind, ScopeID: id, Mode: mode, Summary: summary,
		}
	}

	for _, sc := range order {
		if sc.kind != ScopeGlobal && sc.id == "" {
			continue
		}
		for _, row := range rows {
			if row.ScopeKind != sc.kind || (sc.kind != ScopeGlobal && row.ScopeID != sc.id) {
				continue
			}
			applyRow(&out, row, record)
		}
	}

	keys := make([]string, 0, len(prov))
	for k := range prov {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		out.Provenance = append(out.Provenance, prov[k])
	}
	return out
}

func applyRow(out *Effective, row store.ScopedConfigRow, record func(key, kind, id, mode, summary string)) {
	raw := []byte(row.ValueJSON)
	switch row.Key {
	case KeyInstructions:
		switch row.Mode {
		case ModeDisable:
			out.Instructions = ""
			record(row.Key, row.ScopeKind, row.ScopeID, row.Mode, "disabled")
		case ModeAppend:
			var s string
			if json.Unmarshal(raw, &s) == nil && strings.TrimSpace(s) != "" {
				if out.Instructions != "" {
					out.Instructions += "\n\n"
				}
				out.Instructions += strings.TrimSpace(s)
				record(row.Key, row.ScopeKind, row.ScopeID, row.Mode, "appended")
			}
		default:
			var s string
			if json.Unmarshal(raw, &s) == nil {
				out.Instructions = strings.TrimSpace(s)
				record(row.Key, row.ScopeKind, row.ScopeID, ModeOverride, "overridden")
			}
		}
	case KeyModelDefault:
		if row.Mode == ModeDisable {
			out.ModelDefault = protocol.ModelRef{}
			record(row.Key, row.ScopeKind, row.ScopeID, row.Mode, "disabled")
			return
		}
		var m protocol.ModelRef
		if json.Unmarshal(raw, &m) == nil {
			out.ModelDefault = m
			record(row.Key, row.ScopeKind, row.ScopeID, ModeOverride, m.Provider+"/"+m.ID)
		}
	case KeyModeDefault:
		if row.Mode == ModeDisable {
			out.ModeDefault = ""
			record(row.Key, row.ScopeKind, row.ScopeID, row.Mode, "disabled")
			return
		}
		var m string
		if json.Unmarshal(raw, &m) == nil {
			out.ModeDefault = m
			record(row.Key, row.ScopeKind, row.ScopeID, ModeOverride, m)
		}
	case KeyToolPolicy:
		if row.Mode == ModeDisable {
			out.ToolPolicy = nil
			record(row.Key, row.ScopeKind, row.ScopeID, row.Mode, "disabled")
			return
		}
		var tp protocol.ToolPolicy
		if json.Unmarshal(raw, &tp) == nil {
			cp := protocol.ToolPolicy{Allow: slices.Clone(tp.Allow), Deny: slices.Clone(tp.Deny)}
			out.ToolPolicy = &cp
			record(row.Key, row.ScopeKind, row.ScopeID, ModeOverride, "custom policy")
		}
	case KeyMCPServers:
		switch row.Mode {
		case ModeDisable:
			out.MCPServers = nil
			record(row.Key, row.ScopeKind, row.ScopeID, row.Mode, "disabled")
		case ModeAppend:
			var list []MCPServer
			if json.Unmarshal(raw, &list) == nil {
				out.MCPServers = append(out.MCPServers, list...)
				record(row.Key, row.ScopeKind, row.ScopeID, row.Mode, "appended")
			}
		default:
			var list []MCPServer
			if json.Unmarshal(raw, &list) == nil {
				out.MCPServers = list
				record(row.Key, row.ScopeKind, row.ScopeID, ModeOverride, "overridden")
			}
		}
	case KeyDisabledTools:
		switch row.Mode {
		case ModeDisable:
			out.DisabledTools = nil
			record(row.Key, row.ScopeKind, row.ScopeID, row.Mode, "cleared")
		case ModeAppend:
			var list []string
			if json.Unmarshal(raw, &list) == nil {
				for _, t := range list {
					if !slices.Contains(out.DisabledTools, t) {
						out.DisabledTools = append(out.DisabledTools, t)
					}
				}
				record(row.Key, row.ScopeKind, row.ScopeID, row.Mode, "appended")
			}
		default:
			var list []string
			if json.Unmarshal(raw, &list) == nil {
				out.DisabledTools = list
				record(row.Key, row.ScopeKind, row.ScopeID, ModeOverride, "overridden")
			}
		}
	case KeyCodemode:
		if row.Mode == ModeDisable {
			f := false
			out.Codemode = &f
			record(row.Key, row.ScopeKind, row.ScopeID, row.Mode, "disabled")
			return
		}
		var b bool
		if json.Unmarshal(raw, &b) == nil {
			out.Codemode = &b
			s := "enabled"
			if !b {
				s = "disabled"
			}
			record(row.Key, row.ScopeKind, row.ScopeID, ModeOverride, s)
		}
	}
}

// Service resolves scoped configuration directly over wadad's store.
type Service struct {
	store *store.Store
}

// NewService creates a scoped config cascade resolver over st.
func NewService(st *store.Store) *Service {
	return &Service{store: st}
}

// Effective resolves the cascade for chain.
func (s *Service) Effective(ctx context.Context, chain Scopes) (Effective, error) {
	rows, err := s.store.ListScopedConfig(ctx)
	if err != nil {
		return Effective{}, err
	}
	return Resolve(rows, chain), nil
}

// Set persists one entry at (scopeKind, scopeID, key).
func (s *Service) Set(ctx context.Context, row store.ScopedConfigRow) error {
	return s.store.SetScopedConfig(ctx, row)
}

// Clear removes one entry at (scopeKind, scopeID, key).
func (s *Service) Clear(ctx context.Context, scopeKind, scopeID, key string) error {
	return s.store.DeleteScopedConfig(ctx, scopeKind, scopeID, key)
}

func validateScope(scopeKind, scopeID string) error {
	switch scopeKind {
	case ScopeGlobal:
		if strings.TrimSpace(scopeID) != "" {
			return errors.New("scopeId must be empty for global scope")
		}
	case ScopeProject, ScopeWorkspace, ScopeSession:
		if strings.TrimSpace(scopeID) == "" {
			return fmt.Errorf("scopeId is required for %s scope", scopeKind)
		}
	default:
		return errors.New("scopeKind must be global, project, workspace, or session")
	}
	return nil
}

func validKey(key string) bool {
	switch key {
	case KeyInstructions, KeyModelDefault, KeyModeDefault, KeyToolPolicy, KeyMCPServers, KeyDisabledTools, KeyCodemode:
		return true
	default:
		return false
	}
}

// ValidateClear checks that a config clear request targets a valid scope and known key.
func ValidateClear(scopeKind, scopeID, key string) error {
	if err := validateScope(scopeKind, scopeID); err != nil {
		return err
	}
	if !validKey(key) {
		return fmt.Errorf("unknown config key %q", key)
	}
	return nil
}

// ValidateSet checks that a config set request targets a valid scope, known key,
// supported mode, and JSON value matching the key's schema.
func ValidateSet(scopeKind, scopeID, key, mode string, value json.RawMessage) error {
	if err := ValidateClear(scopeKind, scopeID, key); err != nil {
		return err
	}
	switch mode {
	case ModeOverride, ModeDisable:
	case ModeAppend:
		if key != KeyInstructions && key != KeyMCPServers && key != KeyDisabledTools {
			return fmt.Errorf("mode %q is not supported for key %q", mode, key)
		}
	default:
		return errors.New("mode must be override, append, or disable")
	}
	if mode == ModeDisable {
		return nil
	}
	if len(value) == 0 {
		return fmt.Errorf("value is required for key %q", key)
	}
	switch key {
	case KeyInstructions:
		var s string
		if err := json.Unmarshal(value, &s); err != nil {
			return fmt.Errorf("value for %q must be a JSON string: %w", key, err)
		}
	case KeyModelDefault:
		var m protocol.ModelRef
		if err := json.Unmarshal(value, &m); err != nil {
			return fmt.Errorf("value for %q must be a model reference object: %w", key, err)
		}
	case KeyModeDefault:
		var m string
		if err := json.Unmarshal(value, &m); err != nil {
			return fmt.Errorf("value for %q must be a JSON string: %w", key, err)
		}
		if m != "ask" && m != "full" {
			return fmt.Errorf("value for %q must be \"ask\" or \"full\"", key)
		}
	case KeyToolPolicy:
		var tp protocol.ToolPolicy
		if err := json.Unmarshal(value, &tp); err != nil {
			return fmt.Errorf("value for %q must be a tool policy object: %w", key, err)
		}
	case KeyMCPServers:
		var list []MCPServer
		if err := json.Unmarshal(value, &list); err != nil {
			return fmt.Errorf("value for %q must be an array of MCP server objects: %w", key, err)
		}
	case KeyDisabledTools:
		var list []string
		if err := json.Unmarshal(value, &list); err != nil {
			return fmt.Errorf("value for %q must be an array of strings: %w", key, err)
		}
	case KeyCodemode:
		var b bool
		if err := json.Unmarshal(value, &b); err != nil {
			return fmt.Errorf("value for %q must be a JSON boolean: %w", key, err)
		}
	}
	return nil
}
