package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/google/uuid"
	"wada-desktop-go/internal/daemon/miniapps"
	"wada-desktop-go/internal/daemon/pig"
	"wada-desktop-go/internal/protocol"
)

func (o *Orchestrator) miniAppTools(getCtx func() pig.ChiefContext) []pig.Tool {
	return []pig.Tool{
		{
			Name:        "app_list",
			Label:       "List mini-apps",
			Description: "List active native Hako OpenUI Lang mini-apps in this conversation's workspace.",
			Parameters:  map[string]any{"type": "object", "properties": map[string]any{}, "additionalProperties": false},
			Execute: func(ctx context.Context, _ json.RawMessage) (any, error) {
				here, err := o.workspaceHere(getCtx().Dir)
				if err != nil {
					return nil, err
				}
				return o.store.ListMiniApps(ctx, here.ID)
			},
		},
		{
			Name:        "app_get",
			Label:       "Get mini-app",
			Description: "Read a mini-app's OpenUI Lang source, user state JSON, and revision.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"id": map[string]any{"type": "string", "description": "Mini-app ID from app_list or app_create"},
				},
				"required":             []string{"id"},
				"additionalProperties": false,
			},
			Execute: func(ctx context.Context, params json.RawMessage) (any, error) {
				var in struct {
					ID string `json:"id"`
				}
				if err := json.Unmarshal(params, &in); err != nil {
					return nil, err
				}
				here, err := o.workspaceHere(getCtx().Dir)
				if err != nil {
					return nil, err
				}
				app, ok, err := o.store.GetMiniApp(ctx, in.ID)
				if err != nil {
					return nil, err
				}
				if !ok || app.Archived || app.Workspace != here.ID {
					return nil, errors.New("mini-app not found")
				}
				return app, nil
			},
		},
		{
			Name:  "app_create",
			Label: "Create mini-app",
			Description: "Create and display an interactive native Hako OpenUI Lang mini-app beside the chat. " +
				"Load the /miniapp skill if you need the OpenUI Lang syntax and component list.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"title":  map[string]any{"type": "string"},
					"source": map[string]any{"type": "string", "description": "Full OpenUI Lang program starting with root = App(\"Title\", [...])"},
					"open":   map[string]any{"type": "boolean", "description": "Open beside the chat immediately (default true)"},
				},
				"required":             []string{"title", "source"},
				"additionalProperties": false,
			},
			Execute: func(ctx context.Context, params json.RawMessage) (any, error) {
				var in struct {
					Title  string `json:"title"`
					Source string `json:"source"`
					Open   *bool  `json:"open"`
				}
				if err := json.Unmarshal(params, &in); err != nil {
					return nil, err
				}
				cc := getCtx()
				here, err := o.workspaceHere(cc.Dir)
				if err != nil {
					return nil, err
				}
				problems, ok := miniapps.Check(in.Source)
				if !ok || len(problems) > 0 {
					return map[string]any{"ok": false, "problems": problems, "message": miniapps.FormatProblems(problems)}, nil
				}
				title := strings.TrimSpace(in.Title)
				if title == "" {
					title = "Mini-App"
				}
				saved, err := o.store.UpsertMiniApp(ctx, protocol.MiniApp{
					ID:        uuid.NewString(),
					Workspace: here.ID,
					Session:   cc.SessionID,
					Title:     title,
					Source:    in.Source,
				})
				if err != nil {
					return nil, err
				}
				o.emit(protocol.Event{Kind: protocol.EventAppUpdated, App: &saved})
				if in.Open == nil || *in.Open {
					o.emit(protocol.Event{Kind: protocol.EventAppOpen, App: &saved})
				}
				return map[string]any{"ok": true, "app": saved}, nil
			},
		},
		{
			Name:  "app_update",
			Label: "Update mini-app",
			Description: "Patch or update an existing mini-app's OpenUI Lang program while preserving user $state. " +
				"Only send the statements that change or are new; name = null removes a statement.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"id":    map[string]any{"type": "string"},
					"title": map[string]any{"type": "string"},
					"patch": map[string]any{"type": "string", "description": "OpenUI Lang patch statements to merge onto the current program"},
				},
				"required":             []string{"id", "patch"},
				"additionalProperties": false,
			},
			Execute: func(ctx context.Context, params json.RawMessage) (any, error) {
				var in struct {
					ID    string `json:"id"`
					Title string `json:"title"`
					Patch string `json:"patch"`
				}
				if err := json.Unmarshal(params, &in); err != nil {
					return nil, err
				}
				here, err := o.workspaceHere(getCtx().Dir)
				if err != nil {
					return nil, err
				}
				existing, ok, err := o.store.GetMiniApp(ctx, in.ID)
				if err != nil {
					return nil, err
				}
				if !ok || existing.Archived || existing.Workspace != here.ID {
					return nil, errors.New("mini-app not found")
				}
				merged := miniapps.Merge(existing.Source, in.Patch)
				problems, valid := miniapps.Check(merged)
				if !valid || len(problems) > 0 {
					return map[string]any{"ok": false, "problems": problems, "message": miniapps.FormatProblems(problems)}, nil
				}
				title := strings.TrimSpace(in.Title)
				if title == "" {
					title = existing.Title
				}
				saved, err := o.store.UpsertMiniApp(ctx, protocol.MiniApp{
					ID:        existing.ID,
					Workspace: existing.Workspace,
					Session:   existing.Session,
					Title:     title,
					Source:    merged,
				})
				if err != nil {
					return nil, err
				}
				o.emit(protocol.Event{Kind: protocol.EventAppUpdated, App: &saved})
				return map[string]any{"ok": true, "app": saved}, nil
			},
		},
		{
			Name:        "app_open",
			Label:       "Open mini-app",
			Description: "Open an existing mini-app beside the active chat on the desktop.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"id": map[string]any{"type": "string"},
				},
				"required":             []string{"id"},
				"additionalProperties": false,
			},
			Execute: func(ctx context.Context, params json.RawMessage) (any, error) {
				var in struct {
					ID string `json:"id"`
				}
				if err := json.Unmarshal(params, &in); err != nil {
					return nil, err
				}
				here, err := o.workspaceHere(getCtx().Dir)
				if err != nil {
					return nil, err
				}
				app, ok, err := o.store.GetMiniApp(ctx, in.ID)
				if err != nil {
					return nil, err
				}
				if !ok || app.Archived || app.Workspace != here.ID {
					return nil, errors.New("mini-app not found")
				}
				o.emit(protocol.Event{Kind: protocol.EventAppOpen, App: &app})
				return map[string]any{"ok": true, "app": app}, nil
			},
		},
	}
}
