package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"wada-desktop-go/internal/protocol"
)

// ListMiniApps lists non-archived mini-apps for workspaceID (newest first).
func (s *Store) ListMiniApps(ctx context.Context, workspaceID string) ([]protocol.MiniApp, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, workspace_id, session_id, title, source, state_json, revision, updated_at, archived
		FROM mini_apps WHERE workspace_id = ? AND archived = 0 ORDER BY updated_at DESC`, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []protocol.MiniApp{}
	for rows.Next() {
		app, err := scanMiniApp(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, app)
	}
	return out, rows.Err()
}

// GetMiniApp loads one mini-app by id; ok is false when it does not exist.
func (s *Store) GetMiniApp(ctx context.Context, id string) (protocol.MiniApp, bool, error) {
	row := s.db.QueryRowContext(ctx, `SELECT id, workspace_id, session_id, title, source, state_json, revision, updated_at, archived
		FROM mini_apps WHERE id = ?`, id)
	app, err := scanMiniApp(row)
	if errors.Is(err, sql.ErrNoRows) {
		return protocol.MiniApp{}, false, nil
	}
	if err != nil {
		return protocol.MiniApp{}, false, err
	}
	return app, true, nil
}

// UpsertMiniApp creates a new mini-app or updates an existing one's source and
// title while preserving its stored state_json.
func (s *Store) UpsertMiniApp(ctx context.Context, app protocol.MiniApp) (protocol.MiniApp, error) {
	now := time.Now().UnixMilli()
	stateStr := "{}"
	if len(app.State) > 0 && json.Valid(app.State) {
		stateStr = string(app.State)
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO mini_apps (id, workspace_id, session_id, title, source, state_json, revision, updated_at, archived)
		VALUES (?, ?, ?, ?, ?, ?, 1, ?, 0)
		ON CONFLICT (id) DO UPDATE SET
			title = CASE WHEN excluded.title <> '' THEN excluded.title ELSE mini_apps.title END,
			source = excluded.source,
			revision = mini_apps.revision + 1,
			updated_at = excluded.updated_at,
			archived = 0`,
		app.ID, app.Workspace, app.Session, app.Title, app.Source, stateStr, now)
	if err != nil {
		return protocol.MiniApp{}, err
	}
	saved, _, err := s.GetMiniApp(ctx, app.ID)
	return saved, err
}

// SetMiniAppState replaces a mini-app's persisted JSON state and bumps updated_at.
func (s *Store) SetMiniAppState(ctx context.Context, id string, state json.RawMessage) (protocol.MiniApp, bool, error) {
	stateStr := "{}"
	if len(state) > 0 && json.Valid(state) {
		stateStr = string(state)
	}
	now := time.Now().UnixMilli()
	res, err := s.db.ExecContext(ctx, `UPDATE mini_apps SET state_json = ?, revision = revision + 1, updated_at = ?
		WHERE id = ? AND archived = 0`, stateStr, now, id)
	if err != nil {
		return protocol.MiniApp{}, false, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return protocol.MiniApp{}, false, nil
	}
	app, ok, err := s.GetMiniApp(ctx, id)
	return app, ok, err
}

// DeleteMiniApp marks a mini-app archived so it disappears from active lists.
func (s *Store) DeleteMiniApp(ctx context.Context, id string) (bool, error) {
	now := time.Now().UnixMilli()
	res, err := s.db.ExecContext(ctx, `UPDATE mini_apps SET archived = 1, updated_at = ? WHERE id = ? AND archived = 0`, now, id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

type miniAppScanner interface {
	Scan(dest ...any) error
}

func scanMiniApp(sc miniAppScanner) (protocol.MiniApp, error) {
	var app protocol.MiniApp
	var stateStr string
	var archived int
	if err := sc.Scan(&app.ID, &app.Workspace, &app.Session, &app.Title, &app.Source, &stateStr, &app.Revision, &app.UpdatedAt, &archived); err != nil {
		return protocol.MiniApp{}, err
	}
	if stateStr == "" {
		stateStr = "{}"
	}
	app.State = json.RawMessage(stateStr)
	app.Archived = archived != 0
	return app, nil
}
