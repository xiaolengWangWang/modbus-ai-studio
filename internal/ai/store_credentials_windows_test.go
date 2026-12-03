//go:build windows

package ai

import (
	"modbus-ai-studio/internal/appstore"
	"path/filepath"
	"testing"
)

func TestStoredKeyMigrationAndDeletion(t *testing.T) {
	dir := t.TempDir()
	old := filepath.Join(dir, "old.key")
	if err := SaveKey(old, "secret-test"); err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(dir, "app.db")
	s, err := appstore.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := LoadStoredKey(s, old); err != nil || got != "secret-test" {
		t.Fatalf("%q %v", got, err)
	}
	if err = SaveStoredKey(s, ""); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, err = appstore.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if got, err := LoadStoredKey(s, old); err != nil || got != "" {
		t.Fatalf("deleted key restored: %q %v", got, err)
	}
	if got, err := LoadKey(old); err != nil || got != "secret-test" {
		t.Fatalf("legacy file changed: %q %v", got, err)
	}
}
