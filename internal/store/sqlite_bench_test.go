package store

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
)

func benchMigrations() []Migration {
	return []Migration{{
		Version: 1,
		Up: func(ctx context.Context, tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `CREATE TABLE items (id TEXT PRIMARY KEY, val TEXT NOT NULL, n INTEGER NOT NULL DEFAULT 0)`)
			return err
		},
	}}
}

func BenchmarkOpenEmpty(b *testing.B) {
	ctx := context.Background()
	dir := b.TempDir()
	for i := 0; i < b.N; i++ {
		db, err := Open(ctx, filepath.Join(dir, fmt.Sprintf("e%d.db", i)), "test", benchMigrations())
		if err != nil {
			b.Fatal(err)
		}
		db.Close()
	}
}

func BenchmarkOpenExisting(b *testing.B) {
	ctx := context.Background()
	dir := b.TempDir()
	path := filepath.Join(dir, "x.db")
	db, err := Open(ctx, path, "test", benchMigrations())
	if err != nil {
		b.Fatal(err)
	}
	db.Close()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		db, err := Open(ctx, path, "test", benchMigrations())
		if err != nil {
			b.Fatal(err)
		}
		db.Close()
	}
}

func BenchmarkExecTxInsert(b *testing.B) {
	ctx := context.Background()
	db, err := Open(ctx, filepath.Join(b.TempDir(), "tx.db"), "test", []Migration{{
		Version: 1,
		Up: func(ctx context.Context, tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `CREATE TABLE items (id TEXT, val TEXT NOT NULL, n INTEGER NOT NULL)`)
			return err
		},
	}})
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()
	stmts := make([]Statement, 16)
	for i := range stmts {
		stmts[i] = Statement{SQL: "INSERT INTO items (id, val, n) VALUES (?, ?, ?)", Args: []any{fmt.Sprint(i), "value", i}}
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := ExecTx(ctx, db, stmts); err != nil {
			b.Fatal(err)
		}
	}
}
