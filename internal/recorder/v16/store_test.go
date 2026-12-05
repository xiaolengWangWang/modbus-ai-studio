package v16

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestOpenUnifiedDBCreatesAndReopens(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fresh.sqlite3")
	for i := 0; i < 2; i++ {
		store, err := OpenUnifiedDB(context.Background(), path, ProfileDesktop)
		if err != nil {
			t.Fatalf("open iteration %d: %v", i, err)
		}
		if store.Path() != path {
			t.Fatalf("store path = %q, want %q", store.Path(), path)
		}
		var mode string
		if err := store.writer.QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil {
			t.Fatal(err)
		}
		if mode != "wal" {
			t.Fatalf("journal_mode = %q, want wal", mode)
		}
		var version int64
		if err := store.writer.QueryRow("SELECT MAX(version) FROM schema_migrations").Scan(&version); err != nil {
			t.Fatal(err)
		}
		if version != SchemaVersion {
			t.Fatalf("schema version = %d, want %d", version, SchemaVersion)
		}
		if err := store.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestOpenUnifiedDBRejectsPreviousFormatBeforeWriteOpen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old-format.sqlite3")
	db, err := sql.Open(driverName, path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE sessions(id INTEGER PRIMARY KEY, started_at INTEGER NOT NULL, ended_at INTEGER, protocol TEXT NOT NULL, target TEXT NOT NULL, window INTEGER NOT NULL);
		CREATE TABLE events(id INTEGER PRIMARY KEY, session_id INTEGER NOT NULL, time INTEGER NOT NULL, kind TEXT NOT NULL, detail TEXT NOT NULL, analysis TEXT NOT NULL DEFAULT '');
		INSERT INTO sessions VALUES(1,1000,NULL,'MODBUS_TCP','legacy:502',1);
		INSERT INTO events VALUES(1,1,1100,'READ_FAIL','do not change','');`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = OpenUnifiedDB(context.Background(), path, ProfileDesktop)
	if !errors.Is(err, ErrLegacySchema) {
		t.Fatalf("open error = %v, want ErrLegacySchema", err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatal("unsupported previous-format database was modified")
	}
}

func TestOpenUnifiedDBRejectsFutureSchemaVersion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "future.sqlite3")
	db, err := sql.Open(driverName, path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("CREATE TABLE schema_migrations(version INTEGER PRIMARY KEY, applied_at INTEGER NOT NULL) STRICT; INSERT INTO schema_migrations VALUES(999,1)"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	_, err = OpenUnifiedDB(context.Background(), path, ProfileWebServer)
	if !errors.Is(err, ErrSchemaTooNew) {
		t.Fatalf("open error = %v, want ErrSchemaTooNew", err)
	}
}

func TestOpenUnifiedDBReaderIsReadOnly(t *testing.T) {
	store, err := OpenUnifiedDB(context.Background(), filepath.Join(t.TempDir(), "reader.sqlite3"), ProfileDesktop)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	err = store.WithRead(context.Background(), func(ctx context.Context, conn *sql.Conn) error {
		var queryOnly int
		if err := conn.QueryRowContext(ctx, "PRAGMA query_only").Scan(&queryOnly); err != nil {
			return err
		}
		if queryOnly != 1 {
			t.Fatalf("query_only = %d, want 1", queryOnly)
		}
		_, err := conn.ExecContext(ctx, "INSERT INTO sessions(session_uid,protocol,target,config_json,started_at) VALUES('blocked','modbus','host:502','{}',1)")
		if err == nil {
			t.Fatal("read-only pool accepted a write")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestOpenUnifiedDBUsesDesktopAndWebPoolLimits(t *testing.T) {
	desktop, err := configFor(ProfileDesktop, 16)
	if err != nil {
		t.Fatal(err)
	}
	if desktop.maxOpen != 4 || desktop.maxIdle != 2 || desktop.idleTime != 5*time.Minute {
		t.Fatalf("desktop pool config = %+v", desktop)
	}
	web, err := configFor(ProfileWebServer, 16)
	if err != nil {
		t.Fatal(err)
	}
	if web.maxOpen != 8 || web.maxIdle != 4 || web.idleTime != 3*time.Minute {
		t.Fatalf("web pool config = %+v", web)
	}
	small, err := configFor(ProfileDesktop, 1)
	if err != nil {
		t.Fatal(err)
	}
	if small.maxOpen != 1 || small.maxIdle != 1 {
		t.Fatalf("single-core desktop pool config = %+v", small)
	}
	if _, err := configFor(Profile(99), 4); err == nil {
		t.Fatal("unsupported profile accepted")
	}
}

func TestOpenUnifiedDBEscapesSpecialPaths(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "记录 #100% & + ?")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "packets.sqlite3")
	store, err := OpenUnifiedDB(context.Background(), path, ProfileDesktop)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err := store.writer.Exec("INSERT INTO sessions(session_uid,protocol,target,config_json,started_at) VALUES('path','modbus','host:502','{}',1)"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("database not created at requested path: %v", err)
	}
	entries, err := os.ReadDir(t.TempDir())
	_ = entries
	_ = err
	abs, err := filepath.Abs(path)
	if err != nil {
		t.Fatal(err)
	}
	if store.Path() != abs {
		t.Fatalf("path = %q, want %q", store.Path(), abs)
	}
}

func TestConcurrentOpenUnifiedDBIsIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "concurrent.sqlite3")
	const count = 8
	stores := make([]*Store, count)
	errs := make([]error, count)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			stores[i], errs[i] = OpenUnifiedDB(context.Background(), path, ProfileDesktop)
		}(i)
	}
	close(start)
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Errorf("concurrent open %d: %v", i, err)
		}
	}
	for _, store := range stores {
		if store != nil {
			if err := store.Close(); err != nil {
				t.Error(err)
			}
		}
	}
	db, err := sql.Open(driverName, readDSN(path))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var countVersions int
	if err := db.QueryRow("SELECT COUNT(*) FROM schema_migrations WHERE version=?", SchemaVersion).Scan(&countVersions); err != nil {
		t.Fatal(err)
	}
	if countVersions != 1 {
		t.Fatalf("migration rows = %d, want 1", countVersions)
	}
}

func TestFileURIUsesAbsoluteEscapedPaths(t *testing.T) {
	path := "/tmp/记录 #100% & +/packets?.sqlite3"
	want := "file:///tmp/%E8%AE%B0%E5%BD%95%20%23100%25%20&%20+/packets%3F.sqlite3"
	if runtime.GOOS == "windows" {
		path = `D:\记录 #100% & +\packets?.sqlite3`
		want = "file:///D:/%E8%AE%B0%E5%BD%95%20%23100%25%20&%20+/packets%3F.sqlite3"
	}
	if got := fileURI(path); got != want {
		t.Fatalf("file URI = %q, want %q", got, want)
	}
}

func TestFileURIResolvesRelativePaths(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	got := fileURI(filepath.Join("sub", "..", "记录 #100% & +", "packets.sqlite3"))
	if !strings.HasPrefix(got, "file:///") || strings.Contains(got, "#100%") {
		t.Fatalf("relative URI was not escaped: %q", got)
	}
}
