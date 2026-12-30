// Package search maintains a derived, rebuildable SQLite FTS5 index of
// committed conversation messages for human (Cmd+K) and agent (history_search)
// full-text search.
package search

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unicode"

	dbstore "wada-desktop-go/internal/store"
)

var searchMigrations = []dbstore.Migration{
	{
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
	},
	{
		// entries_fts's UNINDEXED session_id forces a full scan to find a
		// session's rows, so an ordinary table maps each indexed row to its FTS
		// rowid and content digest. The derived index is reindexed on startup.
		Version: 2,
		Up: func(ctx context.Context, tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, `CREATE TABLE entries_index (
				session_id TEXT NOT NULL,
				entry_id TEXT NOT NULL,
				ord INTEGER NOT NULL,
				fts_rowid INTEGER NOT NULL,
				digest BLOB NOT NULL,
				PRIMARY KEY (session_id, entry_id, ord)
			) WITHOUT ROWID`); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, `DELETE FROM entries_fts`)
			return err
		},
	},
}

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

type rowKey struct {
	entryID string
	ord     int
}

type indexedRow struct {
	rowid  int64
	digest []byte
}

// sessionRows returns the index bookkeeping rows for one session.
func sessionRows(ctx context.Context, tx *sql.Tx, sessionID string) (map[rowKey]indexedRow, error) {
	rows, err := tx.QueryContext(ctx, `SELECT entry_id, ord, fts_rowid, digest FROM entries_index WHERE session_id = ?`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[rowKey]indexedRow{}
	for rows.Next() {
		var k rowKey
		var r indexedRow
		if err := rows.Scan(&k.entryID, &k.ord, &r.rowid, &r.digest); err != nil {
			return nil, err
		}
		out[k] = r
	}
	return out, rows.Err()
}

// ReplaceSession replaces all indexed entries for a session atomically. Rows
// whose content is unchanged are left in place, so appending to a conversation
// indexes only the new message.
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
	defer func() { _ = tx.Rollback() }()
	existing, err := sessionRows(ctx, tx, sessionID)
	if err != nil {
		return err
	}
	type change struct {
		key    rowKey
		old    int64 // FTS rowid to delete first, or 0
		insert bool
		entry  Entry
		body   string
		digest [sha256.Size]byte
	}
	var changes []change
	var buf []byte
	ord := map[string]int{}
	for _, e := range entries {
		body := strings.TrimSpace(e.Body)
		if body == "" {
			continue
		}
		key := rowKey{e.EntryID, ord[e.EntryID]}
		ord[e.EntryID]++
		var digest [sha256.Size]byte
		digest, buf = entryDigest(buf, e, body)
		old, ok := existing[key]
		if ok {
			delete(existing, key)
			if bytes.Equal(old.digest, digest[:]) {
				continue
			}
			changes = append(changes, change{key: key, old: old.rowid, insert: true, entry: e, body: body, digest: digest})
			continue
		}
		changes = append(changes, change{key: key, insert: true, entry: e, body: body, digest: digest})
	}
	for key, old := range existing {
		changes = append(changes, change{key: key, old: old.rowid})
	}
	if len(changes) == 0 {
		return nil
	}
	var delFTS, delRow, insFTS, insRow *sql.Stmt
	defer func() {
		for _, s := range []*sql.Stmt{delFTS, delRow, insFTS, insRow} {
			if s != nil {
				_ = s.Close()
			}
		}
	}()
	for _, c := range changes {
		if c.old != 0 {
			if delFTS == nil {
				if delFTS, err = tx.PrepareContext(ctx, `DELETE FROM entries_fts WHERE rowid = ?`); err != nil {
					return err
				}
				if delRow, err = tx.PrepareContext(ctx, `DELETE FROM entries_index WHERE session_id = ? AND entry_id = ? AND ord = ?`); err != nil {
					return err
				}
			}
			if _, err := delFTS.ExecContext(ctx, c.old); err != nil {
				return err
			}
			if _, err := delRow.ExecContext(ctx, sessionID, c.key.entryID, c.key.ord); err != nil {
				return err
			}
		}
		if !c.insert {
			continue
		}
		if insFTS == nil {
			if insFTS, err = tx.PrepareContext(ctx, `INSERT INTO entries_fts (session_id, workspace_id, entry_id, role, ts, title, body) VALUES (?, ?, ?, ?, ?, ?, ?)`); err != nil {
				return err
			}
			if insRow, err = tx.PrepareContext(ctx, `INSERT INTO entries_index (session_id, entry_id, ord, fts_rowid, digest) VALUES (?, ?, ?, ?, ?)`); err != nil {
				return err
			}
		}
		res, err := insFTS.ExecContext(ctx, sessionID, c.entry.Workspace, c.entry.EntryID, c.entry.Role, c.entry.Timestamp, c.entry.Title, c.body)
		if err != nil {
			return err
		}
		rowid, err := res.LastInsertId()
		if err != nil {
			return err
		}
		if _, err := insRow.ExecContext(ctx, sessionID, c.key.entryID, c.key.ord, rowid, c.digest[:]); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// entryDigest hashes every stored field so unchanged entries can be skipped.
func entryDigest(buf []byte, e Entry, body string) ([sha256.Size]byte, []byte) {
	buf = buf[:0]
	for _, s := range []string{e.Workspace, e.EntryID, e.Role, e.Title} {
		buf = binary.LittleEndian.AppendUint64(buf, uint64(len(s)))
		buf = append(buf, s...)
	}
	buf = binary.LittleEndian.AppendUint64(buf, uint64(e.Timestamp))
	buf = binary.LittleEndian.AppendUint64(buf, uint64(len(body)))
	buf = append(buf, body...)
	return sha256.Sum256(buf), buf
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
	tx, err := idx.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	existing, err := sessionRows(ctx, tx, sessionID)
	if err != nil {
		return err
	}
	if len(existing) > 0 {
		del, err := tx.PrepareContext(ctx, `DELETE FROM entries_fts WHERE rowid = ?`)
		if err != nil {
			return err
		}
		defer del.Close()
		for _, old := range existing {
			if _, err := del.ExecContext(ctx, old.rowid); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM entries_index WHERE session_id = ?`, sessionID); err != nil {
			return err
		}
	}
	return tx.Commit()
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
