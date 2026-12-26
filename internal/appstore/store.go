// Package appstore keeps non-packet application data in a separate SQLite file.
package appstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

var ErrNotFound = errors.New("appstore: key not found")

type Store struct {
	writeDB *sql.DB
	readDB  *sql.DB
}

type Entry struct {
	ID        int64
	Kind      string
	Data      []byte
	CreatedAt time.Time
}

const connectionCheckTimeout = 5 * time.Second

func Open(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}

	writeDB, err := sql.Open(driverName, writeDSN(path))
	if err != nil {
		return nil, err
	}
	writeDB.SetMaxOpenConns(1)
	writeDB.SetMaxIdleConns(1)
	fail := func(readDB *sql.DB, cause error) (*Store, error) {
		if readDB != nil {
			_ = readDB.Close()
		}
		_ = writeDB.Close()
		return nil, cause
	}

	ctx, cancel := context.WithTimeout(context.Background(), connectionCheckTimeout)
	err = writeDB.PingContext(ctx)
	cancel()
	if err != nil {
		return fail(nil, fmt.Errorf("ping app database writer: %w", err))
	}
	var journal string
	if err := writeDB.QueryRow("PRAGMA journal_mode").Scan(&journal); err != nil {
		return fail(nil, fmt.Errorf("read app database journal mode: %w", err))
	}
	if journal != "wal" {
		return fail(nil, fmt.Errorf("app database requires WAL mode, got %q", journal))
	}
	var foreignKeys, busyTimeout int
	if err := writeDB.QueryRow("PRAGMA foreign_keys").Scan(&foreignKeys); err != nil {
		return fail(nil, fmt.Errorf("read app database foreign_keys: %w", err))
	}
	if err := writeDB.QueryRow("PRAGMA busy_timeout").Scan(&busyTimeout); err != nil {
		return fail(nil, fmt.Errorf("read app database busy_timeout: %w", err))
	}
	if foreignKeys != 1 || busyTimeout < 5000 {
		return fail(nil, fmt.Errorf("app database connection pragmas not applied: foreign_keys=%d busy_timeout=%d", foreignKeys, busyTimeout))
	}

	if _, err = writeDB.Exec(`CREATE TABLE IF NOT EXISTS settings (key TEXT PRIMARY KEY, value BLOB NOT NULL);
CREATE TABLE IF NOT EXISTS entries (id INTEGER PRIMARY KEY AUTOINCREMENT, kind TEXT NOT NULL, data BLOB NOT NULL, created_at TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS entries_kind_id ON entries(kind, id DESC);`); err != nil {
		return fail(nil, fmt.Errorf("open app database schema: %w", err))
	}

	readDB, err := sql.Open(driverName, readDSN(path))
	if err != nil {
		return fail(nil, fmt.Errorf("open app database reader: %w", err))
	}
	maxOpen := runtime.NumCPU()
	if maxOpen > 4 {
		maxOpen = 4
	}
	if maxOpen < 1 {
		maxOpen = 1
	}
	maxIdle := min(2, maxOpen)
	readDB.SetMaxOpenConns(maxOpen)
	readDB.SetMaxIdleConns(maxIdle)
	readDB.SetConnMaxIdleTime(5 * time.Minute)
	ctx, cancel = context.WithTimeout(context.Background(), connectionCheckTimeout)
	err = readDB.PingContext(ctx)
	cancel()
	if err != nil {
		return fail(readDB, fmt.Errorf("ping app database reader: %w", err))
	}
	var queryOnly int
	if err := readDB.QueryRow("PRAGMA query_only").Scan(&queryOnly); err != nil {
		return fail(readDB, fmt.Errorf("read app database query_only: %w", err))
	}
	if queryOnly != 1 {
		return fail(readDB, fmt.Errorf("app database reader must be query-only, got %d", queryOnly))
	}
	return &Store{writeDB: writeDB, readDB: readDB}, nil
}

func (s *Store) Close() error {
	return errors.Join(s.readDB.Close(), s.writeDB.Close())
}

func (s *Store) Put(key string, value []byte) error {
	if value == nil {
		value = []byte{}
	}
	_, err := s.writeDB.Exec(`INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
	return err
}

// PutIfAbsent atomically initializes a key across concurrent processes.
func (s *Store) PutIfAbsent(key string, value []byte) (bool, error) {
	if value == nil {
		value = []byte{}
	}
	result, err := s.writeDB.Exec(`INSERT OR IGNORE INTO settings(key,value) VALUES(?,?)`, key, value)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}

func (s *Store) Get(key string) ([]byte, error) {
	var b []byte
	err := s.readDB.QueryRow(`SELECT value FROM settings WHERE key=?`, key).Scan(&b)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return b, err
}

func (s *Store) Append(kind string, value []byte) error {
	if value == nil {
		value = []byte{}
	}
	_, err := s.writeDB.Exec(`INSERT INTO entries(kind,data,created_at) VALUES(?,?,?)`, kind, value, time.Now().UTC().Format(time.RFC3339Nano))
	return err
}

func (s *Store) List(kind string, limit int) ([]Entry, error) {
	if limit <= 0 {
		return nil, nil
	}
	rows, err := s.readDB.Query(`SELECT id,kind,data,created_at FROM entries WHERE kind=? ORDER BY id DESC LIMIT ?`, kind, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var entries []Entry
	for rows.Next() {
		var e Entry
		var created string
		if err := rows.Scan(&e.ID, &e.Kind, &e.Data, &created); err != nil {
			return nil, err
		}
		e.CreatedAt, err = time.Parse(time.RFC3339Nano, created)
		if err != nil {
			return nil, err
		}
		entries = append(entries, e)
	}
	return entries, rows.Err()
}

// Write implements io.Writer for the standard logger.
func (s *Store) Write(p []byte) (int, error) {
	if err := s.Append("log", p); err != nil {
		return 0, err
	}
	return len(p), nil
}

const maxLegacyLogBytes = 16 << 20

// ImportLegacyLog atomically imports the old log at most once. The original is retained.
func (s *Store) ImportLegacyLog(path string) error {
	if _, err := s.Get("migration.app.log"); err == nil {
		return nil
	}
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxLegacyLogBytes+1))
	if err != nil {
		return err
	}
	if len(b) > maxLegacyLogBytes {
		return fmt.Errorf("旧日志超过 %d 字节上限", maxLegacyLogBytes)
	}
	tx, err := s.writeDB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`INSERT OR IGNORE INTO settings(key,value) VALUES('migration.app.log',?)`, []byte("done"))
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 0 && len(b) != 0 {
		_, err = tx.Exec(`INSERT INTO entries(kind,data,created_at) VALUES('log',?,?)`, b, time.Now().UTC().Format(time.RFC3339Nano))
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}
