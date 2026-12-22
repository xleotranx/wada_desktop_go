// Package miniapps declares the contract for native Hako OpenUI Lang
// mini-apps persisted in wadad and displayed in companion panes beside chat.
package miniapps

import (
	"context"
	"encoding/json"

	"github.com/xleotranx/wada-kit/kernel"
)

// PaneKind is the tabs.Panes ID used for mini-app tabs.
const PaneKind = "miniapps.view"

var (
	ServiceKey = kernel.NewKey[Service]("miniapps.service")
	// Updated is emitted on the UI thread whenever a mini-app is created,
	// updated, archived, or its persisted state changes.
	Updated = kernel.NewTopic[App]("miniapps.updated")
	// OpenRequested is emitted on the UI thread when an agent or command asks
	// to show a mini-app beside the active chat.
	OpenRequested = kernel.NewTopic[App]("miniapps.open")
)

// App is a persisted Hako mini-app scoped to a workspace.
type App struct {
	ID        string
	Workspace string
	Session   string
	Title     string
	Source    string
	State     json.RawMessage
	Revision  int64
	UpdatedAt int64
	Archived  bool
}

// UpsertResult holds either the saved App or OpenUI Lang validation problems.
type UpsertResult struct {
	App      *App
	Problems []string
}

// Service accesses workspace mini-apps on the connected daemon.
type Service interface {
	ListMiniApps(ctx context.Context, workspace string) ([]App, error)
	GetMiniApp(ctx context.Context, id string) (App, error)
	UpsertMiniApp(ctx context.Context, id, workspace, session, title, source, patch string, open bool) (UpsertResult, error)
	SetMiniAppState(ctx context.Context, id string, state json.RawMessage) (App, error)
	DeleteMiniApp(ctx context.Context, id string) error
	QueryMiniApp(ctx context.Context, workspace, tool string, args json.RawMessage) (json.RawMessage, error)
}
