package appstore

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestPersistenceAndMigration(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.sqlite3")
	old := filepath.Join(dir, "app.log")
	if err := os.WriteFile(old, []byte("legacy log"), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Put("prefs", []byte("settings")); err != nil {
		t.Fatal(err)
	}
	if err = s.Append("workspace", []byte("points")); err != nil {
		t.Fatal(err)
	}
	if err = s.ImportLegacyLog(old); err != nil {
		t.Fatal(err)
	}
	if err = s.ImportLegacyLog(old); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	b, err := s.Get("prefs")
	if err != nil || string(b) != "settings" {
		t.Fatalf("prefs: %q %v", b, err)
	}
	_, err = s.Get("missing")
	if !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	entries, err := s.List("workspace", 10)
	if err != nil || len(entries) != 1 || string(entries[0].Data) != "points" {
		t.Fatalf("workspace: %v %v", entries, err)
	}
	entries, err = s.List("log", 10)
	if err != nil || len(entries) != 1 || string(entries[0].Data) != "legacy log" {
		t.Fatalf("logs: %v %v", entries, err)
	}
}

func TestConcurrentInstancesAndClose(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.sqlite3")
	a, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	b, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	inserted, err := a.PutIfAbsent("first", []byte("original"))
	if err != nil || !inserted {
		t.Fatalf("initialize: %v %v", inserted, err)
	}
	inserted, err = b.PutIfAbsent("first", []byte("replacement"))
	if err != nil || inserted {
		t.Fatalf("duplicate initialize: %v %v", inserted, err)
	}
	value, err := b.Get("first")
	if err != nil || string(value) != "original" {
		t.Fatalf("first: %q %v", value, err)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 40)
	for _, s := range []*Store{a, b} {
		wg.Add(1)
		go func(s *Store) {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				if err := s.Append("log", []byte("test")); err != nil {
					errs <- err
				}
			}
		}(s)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	entries, err := b.List("log", 100)
	if err != nil || len(entries) != 40 {
		t.Fatalf("entries=%d err=%v", len(entries), err)
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	if err := a.Put("after-close", []byte("x")); err == nil {
		t.Fatal("write after close succeeded")
	}
}

func TestSeparateReadOnlyPool(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.sqlite3")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	if s.writeDB == s.readDB {
		t.Fatal("writer and reader must use separate database handles")
	}
	if got := s.readDB.Stats().MaxOpenConnections; got < 1 || got > 4 {
		t.Fatalf("reader pool max connections = %d, want 1..4", got)
	}
	var journal string
	if err := s.writeDB.QueryRow("PRAGMA journal_mode").Scan(&journal); err != nil || journal != "wal" {
		t.Fatalf("writer journal_mode = %q, err=%v", journal, err)
	}
	var queryOnly int
	if err := s.readDB.QueryRow("PRAGMA query_only").Scan(&queryOnly); err != nil || queryOnly != 1 {
		t.Fatalf("reader query_only = %d, err=%v", queryOnly, err)
	}
	if _, err := s.readDB.Exec("INSERT INTO settings(key,value) VALUES('must-not-write',x'01')"); err == nil {
		t.Fatal("read-only pool unexpectedly accepted a write")
	}
	if err := s.Put("visible-after-commit", []byte("ok")); err != nil {
		t.Fatal(err)
	}
	value, err := s.Get("visible-after-commit")
	if err != nil || string(value) != "ok" {
		t.Fatalf("reader did not observe committed writer value: %q, %v", value, err)
	}
}
