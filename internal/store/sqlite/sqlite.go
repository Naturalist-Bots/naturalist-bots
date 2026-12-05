// Package sqlite is a store.Store backed by a single SQLite table (pure Go, no CGO).
package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	_ "modernc.org/sqlite" // driver

	"github.com/Naturalist-Bots/naturalist-bots/internal/store"
)

// Store is a SQLite-backed store.
type Store struct {
	db  *sql.DB
	Now func() time.Time
}

// Open opens (creating if needed) a database at path. Use ":memory:" for a throwaway database.
func Open(path string) (*Store, error) {
	dsn := fmt.Sprintf("file:%s?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)", path)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// One connection serialises all writes and keeps :memory: databases consistent.
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS kv (
		k TEXT PRIMARY KEY,
		v BLOB NOT NULL,
		expires_at INTEGER
	)`); err != nil {
		db.Close()
		return nil, err
	}
	if _, err := db.Exec(`CREATE INDEX IF NOT EXISTS kv_expires ON kv(expires_at) WHERE expires_at IS NOT NULL`); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db, Now: time.Now}, nil
}

func (s *Store) now() int64 { return s.Now().UnixMilli() }

func (s *Store) Get(ctx context.Context, key string) ([]byte, error) {
	var v []byte
	err := s.db.QueryRowContext(ctx,
		`SELECT v FROM kv WHERE k = ? AND (expires_at IS NULL OR expires_at > ?)`, key, s.now()).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, store.ErrNotFound
	}
	return v, err
}

func (s *Store) Put(ctx context.Context, key string, val []byte, ttl time.Duration) error {
	var exp any
	if ttl > 0 {
		exp = s.Now().Add(ttl).UnixMilli()
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO kv (k, v, expires_at) VALUES (?, ?, ?)
		 ON CONFLICT(k) DO UPDATE SET v = excluded.v, expires_at = excluded.expires_at`, key, val, exp)
	return err
}

func (s *Store) Delete(ctx context.Context, key string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM kv WHERE k = ?`, key)
	return err
}

// prefixEnd returns the smallest string greater than every string with the prefix,
// or "" if there is none.
func prefixEnd(prefix string) string {
	b := []byte(prefix)
	for i := len(b) - 1; i >= 0; i-- {
		if b[i] < 0xff {
			b[i]++
			return string(b[:i+1])
		}
	}
	return ""
}

func (s *Store) List(ctx context.Context, prefix string) ([]store.KV, error) {
	var rows *sql.Rows
	var err error
	if end := prefixEnd(prefix); end != "" {
		rows, err = s.db.QueryContext(ctx,
			`SELECT k, v FROM kv WHERE k >= ? AND k < ? AND (expires_at IS NULL OR expires_at > ?) ORDER BY k`,
			prefix, end, s.now())
	} else {
		rows, err = s.db.QueryContext(ctx,
			`SELECT k, v FROM kv WHERE k >= ? AND (expires_at IS NULL OR expires_at > ?) ORDER BY k`,
			prefix, s.now())
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []store.KV
	for rows.Next() {
		var kv store.KV
		if err := rows.Scan(&kv.Key, &kv.Value); err != nil {
			return nil, err
		}
		out = append(out, kv)
	}
	return out, rows.Err()
}

func (s *Store) Update(ctx context.Context, key string, fn func([]byte) ([]byte, error)) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback() //nolint:errcheck // no-op after commit
	var v []byte
	err = tx.QueryRowContext(ctx,
		`SELECT v FROM kv WHERE k = ? AND (expires_at IS NULL OR expires_at > ?)`, key, s.now()).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	nv, err := fn(v)
	if err != nil {
		return true, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE kv SET v = ? WHERE k = ?`, nv, key); err != nil {
		return true, err
	}
	return true, tx.Commit()
}

func (s *Store) Sweep(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM kv WHERE expires_at IS NOT NULL AND expires_at <= ?`, s.now())
	return err
}

func (s *Store) Close() error { return s.db.Close() }

var _ store.Store = (*Store)(nil)
