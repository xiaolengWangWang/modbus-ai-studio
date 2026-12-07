package v16

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	_ "modernc.org/sqlite"
)

func schemaTestDB(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open(driverName, writeDSN(path))
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Ping(); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestMigrateCreatesV16StrictTablesIndexesFTSAndViews(t *testing.T) {
	db := schemaTestDB(t, filepath.Join(t.TempDir(), "v16.sqlite3"))
	if err := migrate(context.Background(), db); err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{"schema_migrations", "sessions", "events", "event_payloads"} {
		var ddl string
		if err := db.QueryRow("SELECT sql FROM sqlite_master WHERE type='table' AND name=?", name).Scan(&ddl); err != nil {
			t.Fatalf("missing core table %s: %v", name, err)
		}
		if !strings.Contains(strings.ToUpper(ddl), "STRICT") {
			t.Errorf("table %s is not STRICT: %s", name, ddl)
		}
	}
	for _, name := range []string{
		"idx_sessions_proto_start",
		"idx_events_sess_id",
		"idx_events_created_id",
		"idx_events_sess_req",
		"idx_events_sess_err",
		"idx_events_sess_dir",
	} {
		var count int
		if err := db.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name=?", name).Scan(&count); err != nil || count != 1 {
			t.Errorf("missing index %s: count=%d err=%v", name, count, err)
		}
	}
	var ftsDDL string
	if err := db.QueryRow("SELECT sql FROM sqlite_master WHERE name='events_fts'").Scan(&ftsDDL); err != nil {
		t.Fatalf("missing events_fts: %v", err)
	}
	if !strings.Contains(strings.ToLower(ftsDDL), "using fts5") {
		t.Fatalf("events_fts is not FTS5: %s", ftsDDL)
	}
	for _, name := range []string{"v_events_readable", "v_session_stats", "v_recent_errors"} {
		var count int
		if err := db.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type='view' AND name=?", name).Scan(&count); err != nil || count != 1 {
			t.Errorf("missing view %s: count=%d err=%v", name, count, err)
		}
	}
	var version, appliedAt int64
	if err := db.QueryRow("SELECT version, applied_at FROM schema_migrations").Scan(&version, &appliedAt); err != nil {
		t.Fatal(err)
	}
	if version != SchemaVersion || appliedAt <= 0 {
		t.Fatalf("migration record = (%d,%d), want version %d and UTC milliseconds", version, appliedAt, SchemaVersion)
	}

	var rttNotNull int
	rows, err := db.Query("PRAGMA table_info(events)")
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var cid, notNull, pk int
		var name, typ string
		var defaultValue sql.NullString
		if err := rows.Scan(&cid, &name, &typ, &notNull, &defaultValue, &pk); err != nil {
			t.Fatal(err)
		}
		if name == "rtt_us" {
			rttNotNull = notNull
		}
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	if rttNotNull != 0 {
		t.Fatal("rtt_us must be nullable so NULL remains distinct from measured zero")
	}
}

func TestMigrateIsIdempotent(t *testing.T) {
	db := schemaTestDB(t, filepath.Join(t.TempDir(), "idempotent.sqlite3"))
	ctx := context.Background()
	if err := migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO sessions(session_uid,protocol,target,config_json,started_at) VALUES('s-1','modbus','127.0.0.1:502','{}',1000)"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO events(session_id,direction,status,created_at,rtt_us,summary) VALUES(1,'RX','SUCCESS',1100,0,'first response')"); err != nil {
		t.Fatal(err)
	}
	if err := migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	var versions, sessions, events int
	if err := db.QueryRow("SELECT COUNT(*) FROM schema_migrations WHERE version=?", SchemaVersion).Scan(&versions); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM sessions").Scan(&sessions); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM events").Scan(&events); err != nil {
		t.Fatal(err)
	}
	if versions != 1 || sessions != 1 || events != 1 {
		t.Fatalf("migration changed existing rows: versions=%d sessions=%d events=%d", versions, sessions, events)
	}
}

func TestMigrateMaintainsFTSAndSessionCounters(t *testing.T) {
	db := schemaTestDB(t, filepath.Join(t.TempDir(), "fts.sqlite3"))
	if err := migrate(context.Background(), db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO sessions(session_uid,protocol,target,config_json,started_at) VALUES('session-fts','modbus','device:502','{}',1000)"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO events(session_id,direction,status,created_at,rtt_us,payload_len,summary) VALUES(1,'RX','TIMEOUT',1200,NULL,4,'timeout response from device')"); err != nil {
		t.Fatal(err)
	}
	var total, failures int
	if err := db.QueryRow("SELECT total_frames,error_frames FROM sessions WHERE id=1").Scan(&total, &failures); err != nil {
		t.Fatal(err)
	}
	if total != 1 || failures != 1 {
		t.Fatalf("session counters = %d/%d, want 1/1", total, failures)
	}
	var found int
	if err := db.QueryRow("SELECT COUNT(*) FROM events_fts WHERE events_fts MATCH 'timeout'").Scan(&found); err != nil || found != 1 {
		t.Fatalf("FTS insert trigger failed: found=%d err=%v", found, err)
	}
	if _, err := db.Exec("UPDATE events SET summary='connection recovered' WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM events_fts WHERE events_fts MATCH 'timeout'").Scan(&found); err != nil || found != 0 {
		t.Fatalf("FTS update did not remove old text: found=%d err=%v", found, err)
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM events_fts WHERE events_fts MATCH 'recovered'").Scan(&found); err != nil || found != 1 {
		t.Fatalf("FTS update did not index new text: found=%d err=%v", found, err)
	}
	if _, err := db.Exec("DELETE FROM events WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM events_fts WHERE events_fts MATCH 'recovered'").Scan(&found); err != nil || found != 0 {
		t.Fatalf("FTS delete trigger failed: found=%d err=%v", found, err)
	}
}

func TestMigrateRejectsFutureVersion(t *testing.T) {
	db := schemaTestDB(t, filepath.Join(t.TempDir(), "future.sqlite3"))
	if _, err := db.Exec("CREATE TABLE schema_migrations(version INTEGER PRIMARY KEY, applied_at INTEGER NOT NULL) STRICT; INSERT INTO schema_migrations VALUES(999,1)"); err != nil {
		t.Fatal(err)
	}
	if err := migrate(context.Background(), db); !errors.Is(err, ErrSchemaTooNew) {
		t.Fatalf("migrate error = %v, want ErrSchemaTooNew", err)
	}
}

func TestMigrateRejectsLegacySchemaWithoutMutation(t *testing.T) {
	db := schemaTestDB(t, filepath.Join(t.TempDir(), "legacy.sqlite3"))
	if _, err := db.Exec(`CREATE TABLE sessions(id INTEGER PRIMARY KEY, started_at INTEGER NOT NULL, ended_at INTEGER, protocol TEXT NOT NULL, target TEXT NOT NULL, window INTEGER NOT NULL);
		CREATE TABLE events(id INTEGER PRIMARY KEY, session_id INTEGER NOT NULL, time INTEGER NOT NULL, kind TEXT NOT NULL, detail TEXT NOT NULL, analysis TEXT NOT NULL DEFAULT '');
		INSERT INTO sessions VALUES(1,1000,NULL,'MODBUS_TCP','legacy:502',1);
		INSERT INTO events VALUES(1,1,1100,'READ_FAIL','legacy event','legacy analysis');`); err != nil {
		t.Fatal(err)
	}
	if err := migrate(context.Background(), db); !errors.Is(err, ErrLegacySchema) {
		t.Fatalf("migrate error = %v, want ErrLegacySchema", err)
	}
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM events WHERE detail='legacy event'").Scan(&count); err != nil || count != 1 {
		t.Fatalf("legacy row changed: count=%d err=%v", count, err)
	}
	var migrations int
	if err := db.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='schema_migrations'").Scan(&migrations); err != nil {
		t.Fatal(err)
	}
	if migrations != 0 {
		t.Fatal("legacy database was partially migrated")
	}
	columns := map[string]bool{}
	rows, err := db.Query("PRAGMA table_info(events)")
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var cid, notNull, pk int
		var name, typ string
		var def sql.NullString
		if err := rows.Scan(&cid, &name, &typ, &notNull, &def, &pk); err != nil {
			t.Fatal(err)
		}
		columns[name] = true
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	if !columns["detail"] || columns["summary"] {
		t.Fatalf("legacy events columns were modified: %#v", columns)
	}
}

func TestConcurrentMigrationsCreateOneVersionRow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "concurrent.sqlite3")
	const count = 8
	dbs := make([]*sql.DB, count)
	for i := range dbs {
		dbs[i] = schemaTestDB(t, path)
	}
	start := make(chan struct{})
	errs := make(chan error, count)
	var ready, done sync.WaitGroup
	ready.Add(count)
	done.Add(count)
	for _, db := range dbs {
		go func(db *sql.DB) {
			defer done.Done()
			ready.Done()
			<-start
			errs <- migrate(context.Background(), db)
		}(db)
	}
	ready.Wait()
	close(start)
	done.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Errorf("concurrent migrate failed: %v", err)
		}
	}
	var versions int
	if err := dbs[0].QueryRow("SELECT COUNT(*) FROM schema_migrations WHERE version=?", SchemaVersion).Scan(&versions); err != nil {
		t.Fatal(err)
	}
	if versions != 1 {
		t.Fatalf("migration version rows=%d, want 1", versions)
	}
}
