// Package search maintains a derived, rebuildable SQLite FTS5 index of
// committed conversation messages for human (Cmd+K) and agent (history_search)
// full-text search.
package search

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unicode"

	dbstore "wada-desktop-go/internal/store"
)

var searchMigrations = []dbstore.Migration{{
	Version: 1,
	Up: func(ctx context.Context, tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `CREATE VIRTUAL TABLE IF NOT EXISTS entries_fts USING fts5(
			session_id UNINDEXED,
			workspace_id UNINDEXED,
			entry_id UNINDEXED,
			role UNINDEXED,
			ts UNINDEXED,
			title,
			body,
			tokenize='porter unicode61'
		)`)
		return err
	},
}}

// Entry is one committed message indexed into FTS5.
type Entry struct {
	SessionID string
	Workspace string
	Title     string
	EntryID   string
	Role      string
	Timestamp int64
	Body      string
}

// Query configures a full-text search query.
type Query struct {
	Text      string
	Workspace string
	SessionID string
	Limit     int
}

// Hit is one matching message returned from Search.
type Hit struct {
	SessionID string `json:"sessionId"`
	Workspace string `json:"workspace,omitempty"`
	Title     string `json:"title,omitempty"`
	EntryID   string `json:"entryId"`
	Role      string `json:"role"`
	Timestamp int64  `json:"timestamp,omitempty"`
	Snippet   string `json:"snippet"`
}

// Index owns the disposable search.sqlite database beside the app database.
type Index struct {
	mu sync.Mutex
	db *sql.DB
}

// Open opens (or creates/rebuilds) <dataDir>/search.sqlite.
func Open(ctx context.Context, dataDir string) (*Index, error) {
	path := filepath.Join(dataDir, "search.sqlite")
	db, err := dbstore.Open(ctx, path, "search", searchMigrations)
	if err != nil {
		// Derived index: rebuild from scratch on corruption or schema mismatch.
		_ = os.Remove(path)
		_ = os.Remove(path + "-wal")
		_ = os.Remove(path + "-shm")
		db, err = dbstore.Open(ctx, path, "search", searchMigrations)
		if err != nil {
			return nil, err
		}
	}
	return &Index{db: db}, nil
}

// Close closes search.sqlite.
func (idx *Index) Close() error {
	if idx == nil {
		return nil
	}
	idx.mu.Lock()
	defer idx.mu.Unlock()
	if idx.db == nil {
		return nil
	}
	err := idx.db.Close()
	idx.db = nil
	return err
}

// ReplaceSession replaces all indexed entries for a session atomically.
func (idx *Index) ReplaceSession(ctx context.Context, sessionID string, entries []Entry) error {
	if idx == nil || sessionID == "" {
		return nil
	}
	idx.mu.Lock()
	defer idx.mu.Unlock()
	if idx.db == nil {
		return errors.New("search index is closed")
	}
	tx, err := idx.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM entries_fts WHERE session_id = ?`, sessionID); err != nil {
		_ = tx.Rollback()
		return err
	}
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO entries_fts (session_id, workspace_id, entry_id, role, ts, title, body) VALUES (?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	defer stmt.Close()
	for _, e := range entries {
		body := strings.TrimSpace(e.Body)
		if body == "" {
			continue
		}
		if _, err := stmt.ExecContext(ctx, sessionID, e.Workspace, e.EntryID, e.Role, e.Timestamp, e.Title, body); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}

// DeleteSession removes every indexed entry belonging to sessionID.
func (idx *Index) DeleteSession(ctx context.Context, sessionID string) error {
	if idx == nil || sessionID == "" {
		return nil
	}
	idx.mu.Lock()
	defer idx.mu.Unlock()
	if idx.db == nil {
		return nil
	}
	_, err := idx.db.ExecContext(ctx, `DELETE FROM entries_fts WHERE session_id = ?`, sessionID)
	return err
}

// Search runs a sanitized FTS5 MATCH query and returns ranked snippet hits.
func (idx *Index) Search(ctx context.Context, q Query) ([]Hit, error) {
	if idx == nil {
		return []Hit{}, nil
	}
	match := sanitizeQuery(q.Text)
	if match == "" {
		return []Hit{}, nil
	}
	limit := q.Limit
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	var conds []string
	var args []any
	conds = append(conds, `entries_fts MATCH ?`)
	args = append(args, match)
	if q.SessionID != "" {
		conds = append(conds, `session_id = ?`)
		args = append(args, q.SessionID)
	}
	if q.Workspace != "" {
		conds = append(conds, `workspace_id = ?`)
		args = append(args, q.Workspace)
	}
	args = append(args, limit)
	query := `SELECT session_id, workspace_id, title, entry_id, role, ts, snippet(entries_fts, 6, '[', ']', '…', 18)
		FROM entries_fts WHERE ` + strings.Join(conds, " AND ") + ` ORDER BY rank LIMIT ?`

	idx.mu.Lock()
	defer idx.mu.Unlock()
	if idx.db == nil {
		return nil, errors.New("search index is closed")
	}
	rows, err := idx.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	hits := []Hit{}
	for rows.Next() {
		var h Hit
		if err := rows.Scan(&h.SessionID, &h.Workspace, &h.Title, &h.EntryID, &h.Role, &h.Timestamp, &h.Snippet); err != nil {
			return nil, err
		}
		hits = append(hits, h)
	}
	return hits, rows.Err()
}

// sanitizeQuery splits user text into safe quoted FTS5 prefix tokens so special
// punctuation (-, :, ", *, parentheses, boolean keywords) never errors.
func sanitizeQuery(raw string) string {
	var tokens []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			word := cur.String()
			cur.Reset()
			switch strings.ToUpper(word) {
			case "AND", "OR", "NOT", "NEAR":
				return
			}
			tok := strings.ReplaceAll(word, `"`, `""`)
			tokens = append(tokens, `"`+tok+`"*`)
		}
	}
	for _, r := range raw {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' {
			cur.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	if len(tokens) > 12 {
		tokens = tokens[:12]
	}
	return strings.Join(tokens, " ")
}
