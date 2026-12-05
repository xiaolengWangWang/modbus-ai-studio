package v16

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

var openMu sync.Mutex

const (
	pingTimeout = 5 * time.Second
	busyTimeout = 5000
)

type Profile uint8

const (
	ProfileDesktop Profile = iota + 1
	ProfileWebServer
)

type poolConfig struct {
	maxOpen int
	maxIdle int
	idleTime time.Duration
}

func configFor(profile Profile, cpuCount int) (poolConfig, error) {
	if cpuCount < 1 {
		cpuCount = 1
	}
	switch profile {
	case ProfileDesktop:
		maxOpen := min(4, cpuCount)
		return poolConfig{maxOpen: maxOpen, maxIdle: min(2, maxOpen), idleTime: 5 * time.Minute}, nil
	case ProfileWebServer:
		maxOpen := min(8, cpuCount)
		return poolConfig{maxOpen: maxOpen, maxIdle: min(4, maxOpen), idleTime: 3 * time.Minute}, nil
	default:
		return poolConfig{}, fmt.Errorf("unsupported SQLite profile %d", profile)
	}
}

type Store struct {
	path    string
	profile Profile
	writer  *sql.DB
	reader  *sql.DB
	config  poolConfig
}

func OpenUnifiedDB(ctx context.Context, path string, profile Profile) (*Store, error) {
	// Serialize process-local initialization to avoid racing BEGIN IMMEDIATE
	// and journal_mode transitions for the same or different database paths.
	openMu.Lock()
	defer openMu.Unlock()
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("SQLite database path is empty")
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve SQLite path: %w", err)
	}
	cfg, err := configFor(profile, runtime.NumCPU())
	if err != nil {
		return nil, err
	}
	if err := preflightExisting(ctx, absolute); err != nil {
		return nil, err
	}

	writer, err := sql.Open(driverName, writeDSN(absolute))
	if err != nil {
		return nil, fmt.Errorf("open SQLite writer: %w", err)
	}
	writer.SetMaxOpenConns(1)
	writer.SetMaxIdleConns(1)
	writer.SetConnMaxIdleTime(0)
	writer.SetConnMaxLifetime(0)

	cleanupWriter := func(cause error) (*Store, error) {
		return nil, errors.Join(cause, writer.Close())
	}
	pingCtx, cancel := context.WithTimeout(ctx, pingTimeout)
	err = writer.PingContext(pingCtx)
	cancel()
	if err != nil {
		return cleanupWriter(fmt.Errorf("ping SQLite writer: %w", err))
	}

	if err := verifyWriter(ctx, writer); err != nil {
		return cleanupWriter(err)
	}
	// Migrate only after the read-only preflight; enable WAL only after the
	// database has been positively identified as a supported v1.6 store.
	if err := migrate(ctx, writer); err != nil {
		return cleanupWriter(err)
	}
	var journalMode string
	if err := writer.QueryRowContext(ctx, "PRAGMA journal_mode=WAL").Scan(&journalMode); err != nil {
		return cleanupWriter(fmt.Errorf("enable SQLite WAL: %w", err))
	}
	if journalMode != "wal" {
		return cleanupWriter(fmt.Errorf("SQLite WAL unavailable: journal_mode=%q", journalMode))
	}

	reader, err := sql.Open(driverName, readDSN(absolute))
	if err != nil {
		return cleanupWriter(fmt.Errorf("open SQLite reader: %w", err))
	}
	reader.SetMaxOpenConns(cfg.maxOpen)
	reader.SetMaxIdleConns(cfg.maxIdle)
	reader.SetConnMaxIdleTime(cfg.idleTime)
	reader.SetConnMaxLifetime(0)

	pingCtx, cancel = context.WithTimeout(ctx, pingTimeout)
	err = reader.PingContext(pingCtx)
	cancel()
	if err != nil {
		return nil, errors.Join(fmt.Errorf("ping SQLite reader: %w", err), reader.Close(), writer.Close())
	}
	if err := verifyReader(ctx, reader); err != nil {
		return nil, errors.Join(err, reader.Close(), writer.Close())
	}

	return &Store{path: absolute, profile: profile, writer: writer, reader: reader, config: cfg}, nil
}

func preflightExisting(ctx context.Context, path string) error {
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("stat SQLite database: %w", err)
	}
	if info.IsDir() {
		return fmt.Errorf("SQLite database path is a directory: %s", path)
	}
	if info.Size() == 0 {
		return nil
	}

	db, err := sql.Open(driverName, readDSN(path))
	if err != nil {
		return fmt.Errorf("open existing SQLite database read-only: %w", err)
	}
	defer db.Close()
	pingCtx, cancel := context.WithTimeout(ctx, pingTimeout)
	err = db.PingContext(pingCtx)
	cancel()
	if err != nil {
		return fmt.Errorf("existing file is not a readable SQLite database: %w", err)
	}

	var migrations int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='schema_migrations'").Scan(&migrations); err != nil {
		return fmt.Errorf("inspect existing SQLite schema: %w", err)
	}
	var userTables int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%'").Scan(&userTables); err != nil {
		return fmt.Errorf("inspect existing SQLite tables: %w", err)
	}
	if migrations == 0 && userTables != 0 {
		return fmt.Errorf("%w: %s", ErrLegacySchema, path)
	}
	if migrations == 1 {
		var current sql.NullInt64
		if err := db.QueryRowContext(ctx, "SELECT MAX(version) FROM schema_migrations").Scan(&current); err != nil {
			return fmt.Errorf("%w: inspect schema version: %v", ErrInvalidSchema, err)
		}
		if current.Valid && current.Int64 > SchemaVersion {
			return fmt.Errorf("%w: found %d, supported %d", ErrSchemaTooNew, current.Int64, SchemaVersion)
		}
		if current.Valid && current.Int64 == SchemaVersion {
			if err := validateSchema(ctx, db); err != nil {
				return err
			}
		} else if userTables > 1 {
			return fmt.Errorf("%w: schema_migrations is empty in a non-empty database", ErrLegacySchema)
		}
	}
	return nil
}

func verifyWriter(ctx context.Context, db *sql.DB) error {
	checks := []struct {
		pragma string
		want   int
	}{
		{"foreign_keys", 1},
		{"busy_timeout", busyTimeout},
	}
	for _, check := range checks {
		var got int
		if err := db.QueryRowContext(ctx, "PRAGMA "+check.pragma).Scan(&got); err != nil {
			return fmt.Errorf("verify SQLite writer %s: %w", check.pragma, err)
		}
		if got < check.want {
			return fmt.Errorf("SQLite writer %s=%d, want >=%d", check.pragma, got, check.want)
		}
	}
	return nil
}

func verifyReader(ctx context.Context, db *sql.DB) error {
	for _, check := range []struct {
		pragma string
		want   int
	}{{"query_only", 1}, {"busy_timeout", busyTimeout}} {
		var got int
		if err := db.QueryRowContext(ctx, "PRAGMA "+check.pragma).Scan(&got); err != nil {
			return fmt.Errorf("verify SQLite reader %s: %w", check.pragma, err)
		}
		if got < check.want {
			return fmt.Errorf("SQLite reader %s=%d, want >=%d", check.pragma, got, check.want)
		}
	}
	return nil
}

func (s *Store) Path() string {
	if s == nil {
		return ""
	}
	return s.path
}

func (s *Store) Close() error {
	if s == nil {
		return nil
	}
	var readerErr, writerErr error
	if s.reader != nil {
		readerErr = s.reader.Close()
	}
	if s.writer != nil {
		writerErr = s.writer.Close()
	}
	return errors.Join(readerErr, writerErr)
}

// WithRead pins one read connection for the callback. Rows must be consumed
// and closed before the callback returns; callers must not retain conn.
func (s *Store) WithRead(ctx context.Context, fn func(context.Context, *sql.Conn) error) error {
	if s == nil || s.reader == nil {
		return errors.New("SQLite store is closed")
	}
	conn, err := s.reader.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	return fn(ctx, conn)
}
