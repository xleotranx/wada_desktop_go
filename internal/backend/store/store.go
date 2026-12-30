// Package store persists Wada's projects, workspaces, schedules, mini-apps,
// and scoped config in pure-Go SQLite.
package store

import (
	"context"
	"database/sql"
	"path/filepath"

	dbstore "wada-desktop-go/internal/store"
)

var migrations = []dbstore.Migration{{
	Version: 1,
	Up: func(ctx context.Context, tx *sql.Tx) error {
		for _, stmt := range []string{
			`CREATE TABLE projects (
				id             TEXT PRIMARY KEY,
				root           TEXT NOT NULL,
				name           TEXT NOT NULL,
				created        INTEGER NOT NULL,
				archived       INTEGER NOT NULL,
				trusted_config TEXT NOT NULL DEFAULT '')`,
			`CREATE UNIQUE INDEX projects_active_root ON projects(root) WHERE archived = 0`,
			`CREATE TABLE workspaces (
				id             TEXT PRIMARY KEY,
				project        TEXT NOT NULL REFERENCES projects(id),
				isolation      TEXT NOT NULL,
				dir            TEXT NOT NULL,
				title          TEXT NOT NULL,
				created        INTEGER NOT NULL,
				archived       INTEGER NOT NULL,
				worktree_root  TEXT NOT NULL DEFAULT '',
				owned          INTEGER NOT NULL DEFAULT 0,
				branch         TEXT NOT NULL DEFAULT '',
				base_ref       TEXT NOT NULL DEFAULT '',
				pr             INTEGER NOT NULL DEFAULT 0,
				port_base      INTEGER NOT NULL DEFAULT 0,
				auto_name      INTEGER NOT NULL DEFAULT 0,
				trusted_config TEXT NOT NULL DEFAULT '')`,
			`CREATE UNIQUE INDEX workspaces_active_dir ON workspaces(dir) WHERE archived = 0`,
			`CREATE TABLE schedules (
				id   TEXT PRIMARY KEY,
				data TEXT NOT NULL)`,
			`CREATE TABLE mini_apps (
				id           TEXT PRIMARY KEY,
				workspace_id TEXT NOT NULL,
				session_id   TEXT NOT NULL DEFAULT '',
				title        TEXT NOT NULL,
				source       TEXT NOT NULL,
				state_json   TEXT NOT NULL DEFAULT '{}',
				revision     INTEGER NOT NULL DEFAULT 1,
				updated_at   INTEGER NOT NULL,
				archived     INTEGER NOT NULL DEFAULT 0)`,
			`CREATE INDEX mini_apps_workspace ON mini_apps(workspace_id, archived, updated_at DESC)`,
			`CREATE TABLE scoped_config (
				scope_kind TEXT NOT NULL,
				scope_id   TEXT NOT NULL,
				key        TEXT NOT NULL,
				mode       TEXT NOT NULL,
				value_json TEXT NOT NULL,
				updated_at INTEGER NOT NULL,
				PRIMARY KEY (scope_kind, scope_id, key))`,
		} {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				return err
			}
		}
		return nil
	},
}}

// Store owns the app's local SQLite database.
type Store struct {
	db *sql.DB
}

// Open opens or initializes the local database inside dataDir.
func Open(ctx context.Context, dataDir string) (*Store, error) {
	db, err := dbstore.Open(ctx, filepath.Join(dataDir, "wada.db"), "backend", migrations)
	if err != nil {
		return nil, err
	}
	return &Store{db: db}, nil
}

func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}
