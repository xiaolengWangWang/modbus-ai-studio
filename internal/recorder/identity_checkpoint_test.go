package recorder

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"modbus-ai-studio/internal/modbus"
)

func TestLegacyIdentityMigrationAndRotation(t *testing.T) {
	r, err := Open(filepath.Join(t.TempDir(), "packets.sqlite3"))
	if err != nil { t.Fatal(err) }
	defer r.Close()
	id, err := r.StartSession(modbus.ModeTCP, "simulator", 1)
	if err != nil { t.Fatal(err) }
	var uid string
	if err := r.db.QueryRow("SELECT session_uid FROM sessions WHERE id=?", id).Scan(&uid); err != nil || uid == "" { t.Fatalf("uid=%q err=%v", uid, err) }
	var version int
	if err := r.db.QueryRow("SELECT version FROM schema_migrations WHERE version=?", legacyIdentityMigration).Scan(&version); err != nil { t.Fatal(err) }
	r.dbMu.Lock()
	err = r.rotateLocked()
	if err == nil { err = r.ensureSessionLocked(id) }
	r.dbMu.Unlock()
	if err != nil { t.Fatal(err) }
	var next string
	if err := r.db.QueryRow("SELECT session_uid FROM sessions WHERE id=?", id).Scan(&next); err != nil || next != uid { t.Fatalf("uid changed: %q -> %q, err=%v", uid, next, err) }
	if err := migrate(r.db); err != nil { t.Fatal(err) }
	var count int
	if err := r.db.QueryRow("SELECT count(*) FROM schema_migrations WHERE version=?", legacyIdentityMigration).Scan(&count); err != nil || count != 1 { t.Fatalf("migration ledger count=%d err=%v", count, err) }
}

func TestCheckpointDoesNotTreatBusyAsSuccess(t *testing.T) {
	path := filepath.Join(t.TempDir(), "checkpoint.sqlite3")
	db, err := openDatabase(path)
	if err != nil { t.Fatal(err) }
	defer db.Close()
	if _, err := db.Exec("PRAGMA busy_timeout=0"); err != nil { t.Fatal(err) }
	if _, err := db.Exec("CREATE TABLE checkpoint_fixture(x INTEGER); INSERT INTO checkpoint_fixture VALUES(1)"); err != nil { t.Fatal(err) }
	reader, err := openReadPool(path, false)
	if err != nil { t.Fatal(err) }
	defer reader.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	tx, err := reader.BeginTx(ctx, nil)
	if err != nil { t.Fatal(err) }
	defer tx.Rollback()
	var n int
	if err := tx.QueryRow("SELECT count(*) FROM checkpoint_fixture").Scan(&n); err != nil { t.Fatal(err) }
	if _, err := db.Exec("INSERT INTO checkpoint_fixture VALUES(2)"); err != nil { t.Fatal(err) }
	if err := checkpointVolume(db); err == nil { t.Fatal("active external reader must prevent successful truncate checkpoint") }
	if err := tx.Rollback(); err != nil { t.Fatal(err) }
	if err := checkpointVolume(db); err != nil { t.Fatal(err) }
}
