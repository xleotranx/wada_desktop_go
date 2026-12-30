package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"wada-desktop-go/internal/backend/pig"
	"wada-desktop-go/internal/backend/search"
)

func (o *Orchestrator) memoryTools(getCtx func() pig.ChiefContext) []pig.Tool {
	return []pig.Tool{
		{
			Name:        "history_search",
			Label:       "Search conversation history",
			Description: "Search indexed user and assistant messages across this session, this workspace, or all conversations.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"query": map[string]any{"type": "string"},
					"scope": map[string]any{"type": "string", "enum": []string{"session", "workspace", "all"}},
					"limit": map[string]any{"type": "integer"},
				},
				"required":             []string{"query"},
				"additionalProperties": false,
			},
			Execute: func(ctx context.Context, params json.RawMessage) (any, error) {
				var in struct {
					Query string `json:"query"`
					Scope string `json:"scope"`
					Limit int    `json:"limit"`
				}
				if err := json.Unmarshal(params, &in); err != nil {
					return nil, err
				}
				cc := getCtx()
				q := search.Query{Text: in.Query, Limit: in.Limit}
				switch in.Scope {
				case "session", "":
					q.SessionID = cc.SessionID
				case "workspace":
					if o.workspaces == nil {
						return nil, errors.New("workspaces unavailable")
					}
					w, err := o.workspaceHere(cc.Dir)
					if err != nil {
						return nil, err
					}
					q.Workspace = w.ID
				case "all":
				default:
					return nil, fmt.Errorf("invalid scope %q: must be session, workspace, or all", in.Scope)
				}
				return o.search.Search(ctx, q)
			},
		},
		{
			Name:        "history_read",
			Label:       "Read earlier conversation entries",
			Description: "Read full text of earlier committed messages from this session or another session by entry ID.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"session":   map[string]any{"type": "string", "description": "Optional session ID (defaults to current session)"},
					"entry_ids": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"limit":     map[string]any{"type": "integer"},
				},
				"additionalProperties": false,
			},
			Execute: func(ctx context.Context, params json.RawMessage) (any, error) {
				var in struct {
					Session  string   `json:"session"`
					EntryIDs []string `json:"entry_ids"`
					Limit    int      `json:"limit"`
				}
				if err := json.Unmarshal(params, &in); err != nil {
					return nil, err
				}
				sid := strings.TrimSpace(in.Session)
				if sid == "" {
					sid = getCtx().SessionID
				}
				entries, err := o.pig.SearchableEntries(ctx, sid)
				if err != nil {
					return nil, err
				}
				limit := in.Limit
				if limit <= 0 || limit > 40 {
					limit = 15
				}
				want := map[string]bool{}
				for _, id := range in.EntryIDs {
					want[id] = true
				}
				var out []any
				for _, e := range entries {
					if len(want) > 0 && !want[e.EntryID] {
						continue
					}
					out = append(out, e)
					if len(out) >= limit {
						break
					}
				}
				return out, nil
			},
		},
	}
}
