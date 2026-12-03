// Package appstore keeps non-packet application data in a separate SQLite file.
package appstore

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

var ErrNotFound = errors.New("appstore: key not found")

type Store struct{ db *sql.DB }
type Entry struct {
	ID        int64
	Kind      string
	Data      []byte
	CreatedAt time.Time
}

func Open(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	db, err := sql.Open(driverName, writeDSN(path))
	if err != nil {
		return nil, err
	}
	// A single connection preserves transaction ordering within each process.
	db.SetMaxOpenConns(1)
	if _, err = db.Exec(`CREATE TABLE IF NOT EXISTS settings (key TEXT PRIMARY KEY, value BLOB NOT NULL);
CREATE TABLE IF NOT EXISTS entries (id INTEGER PRIMARY KEY AUTOINCREMENT, kind TEXT NOT NULL, data BLOB NOT NULL, created_at TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS entries_kind_id ON entries(kind, id DESC);`); err != nil {
		db.Close()
		return nil, fmt.Errorf("open app database: %w", err)
	}
	return &Store{db: db}, nil
}

func (s *Store) Close() error { return s.db.Close() }
func (s *Store) Put(key string, value []byte) error {
	if value == nil {
		value = []byte{}
	}
	_, err := s.db.Exec(`INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
	return err
}

// PutIfAbsent atomically initializes a key across concurrent processes.
func (s *Store) PutIfAbsent(key string, value []byte) (bool, error) {
	if value == nil {
		value = []byte{}
	}
	result, err := s.db.Exec(`INSERT OR IGNORE INTO settings(key,value) VALUES(?,?)`, key, value)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}
func (s *Store) Get(key string) ([]byte, error) {
	var b []byte
	err := s.db.QueryRow(`SELECT value FROM settings WHERE key=?`, key).Scan(&b)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return b, err
}
func (s *Store) Append(kind string, value []byte) error {
	if value == nil {
		value = []byte{}
	}
	_, err := s.db.Exec(`INSERT INTO entries(kind,data,created_at) VALUES(?,?,?)`, kind, value, time.Now().UTC().Format(time.RFC3339Nano))
	return err
}
func (s *Store) List(kind string, limit int) ([]Entry, error) {
	if limit <= 0 {
		return nil, nil
	}
	rows, err := s.db.Query(`SELECT id,kind,data,created_at FROM entries WHERE kind=? ORDER BY id DESC LIMIT ?`, kind, limit)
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

// ImportLegacyLog atomically imports the old log at most once. The original is retained.
func (s *Store) ImportLegacyLog(path string) error {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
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
