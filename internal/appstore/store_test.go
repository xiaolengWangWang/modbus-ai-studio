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
