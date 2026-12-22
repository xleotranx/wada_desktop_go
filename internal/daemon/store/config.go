package store

import (
	"context"
	"encoding/json"
	"time"
)

// ScopedConfigRow is one stored override/append/disable entry in scoped_config.
type ScopedConfigRow struct {
	ScopeKind string
	ScopeID   string
	Key       string
	Mode      string
	ValueJSON string
	UpdatedAt int64
}

// ListScopedConfig returns all entries matching any of the provided scope pairs.
func (s *Store) ListScopedConfig(ctx context.Context) ([]ScopedConfigRow, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT scope_kind, scope_id, key, mode, value_json, updated_at FROM scoped_config`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ScopedConfigRow
	for rows.Next() {
		var r ScopedConfigRow
		if err := rows.Scan(&r.ScopeKind, &r.ScopeID, &r.Key, &r.Mode, &r.ValueJSON, &r.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// SetScopedConfig writes or replaces one scoped config entry.
func (s *Store) SetScopedConfig(ctx context.Context, row ScopedConfigRow) error {
	if row.ScopeKind == "global" {
		row.ScopeID = ""
	}
	val := row.ValueJSON
	if val == "" || !json.Valid([]byte(val)) {
		val = "null"
	}
	now := time.Now().UnixMilli()
	_, err := s.db.ExecContext(ctx, `INSERT INTO scoped_config (scope_kind, scope_id, key, mode, value_json, updated_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (scope_kind, scope_id, key) DO UPDATE SET
			mode = excluded.mode,
			value_json = excluded.value_json,
			updated_at = excluded.updated_at`,
		row.ScopeKind, row.ScopeID, row.Key, row.Mode, val, now)
	return err
}

// DeleteScopedConfig removes one scoped config entry so the scope inherits again.
func (s *Store) DeleteScopedConfig(ctx context.Context, scopeKind, scopeID, key string) error {
	if scopeKind == "global" {
		scopeID = ""
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM scoped_config WHERE scope_kind = ? AND scope_id = ? AND key = ?`,
		scopeKind, scopeID, key)
	return err
}
