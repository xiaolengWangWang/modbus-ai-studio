package v16

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

const SchemaVersion int64 = 1

var (
	ErrLegacySchema = errors.New("previous-format SQLite database is unsupported by v1.6; create a new database")
	ErrSchemaTooNew = errors.New("SQLite schema version is newer than this application supports")
	ErrInvalidSchema = errors.New("SQLite v1.6 schema is incomplete or invalid")
)

type migrationConn interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func migrate(ctx context.Context, db *sql.DB) error {
	conn, err := db.Conn(ctx)
	if err != nil { return err }
	defer conn.Close()

	if err := beginImmediateWithRetry(ctx, conn); err != nil {
		return fmt.Errorf("begin SQLite schema migration: %w", err)
	}
	committed := false
	defer func() {
		if !committed { _, _ = conn.ExecContext(context.Background(), "ROLLBACK") }
	}()

	hasMigrations, err := objectExists(ctx, conn, "table", "schema_migrations")
	if err != nil { return err }
	if !hasMigrations {
		count, err := userTableCount(ctx, conn)
		if err != nil { return err }
		if count != 0 { return fmt.Errorf("%w: found %d existing user tables", ErrLegacySchema, count) }
		if err := applyBaseline(ctx, conn); err != nil { return err }
	} else {
		var current sql.NullInt64
		if err := conn.QueryRowContext(ctx, "SELECT MAX(version) FROM schema_migrations").Scan(&current); err != nil {
			return fmt.Errorf("%w: read schema_migrations: %v", ErrInvalidSchema, err)
		}
		if current.Valid && current.Int64 > SchemaVersion {
			return fmt.Errorf("%w: found %d, supported %d", ErrSchemaTooNew, current.Int64, SchemaVersion)
		}
		if current.Valid && current.Int64 == SchemaVersion {
			if err := validateSchema(ctx, conn); err != nil { return err }
		} else {
			count, err := userTableCountExceptMigrations(ctx, conn)
			if err != nil { return err }
			if count != 0 {
				return fmt.Errorf("%w: schema_migrations has no supported baseline but %d other tables exist", ErrLegacySchema, count)
			}
			if err := applyBaseline(ctx, conn); err != nil { return err }
		}
	}
	if err := validateSchema(ctx, conn); err != nil { return err }
	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		return fmt.Errorf("commit SQLite schema migration: %w", err)
	}
	committed = true
	return nil
}

// BEGIN IMMEDIATE can fail transiently when independent processes initialize
// the same new database at once. Retry only lock contention, bounded by context
// and a five-second deadline; never retry schema or I/O errors.
func beginImmediateWithRetry(ctx context.Context, conn *sql.Conn) error {
	deadline := time.Now().Add(5 * time.Second)
	delay := 5 * time.Millisecond
	for {
		_, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE")
		if err == nil { return nil }
		if !isSQLiteBusy(err) { return err }
		if time.Now().After(deadline) { return err }
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			if !timer.Stop() { <-timer.C }
			return ctx.Err()
		case <-timer.C:
		}
		if delay < 100*time.Millisecond { delay *= 2 }
	}
}

func isSQLiteBusy(err error) bool {
	if err == nil { return false }
	message := strings.ToUpper(err.Error())
	return strings.Contains(message, "SQLITE_BUSY") ||
		strings.Contains(message, "SQLITE_LOCKED") ||
		strings.Contains(message, "DATABASE IS LOCKED")
}

func applyBaseline(ctx context.Context, conn migrationConn) error {
	if _, err := conn.ExecContext(ctx, schemaV1); err != nil {
		return fmt.Errorf("create SQLite v1.6 schema: %w", err)
	}
	if _, err := conn.ExecContext(ctx,
		"INSERT OR IGNORE INTO schema_migrations(version, applied_at) VALUES(?, ?)",
		SchemaVersion, time.Now().UTC().UnixMilli(),
	); err != nil { return fmt.Errorf("record SQLite schema migration: %w", err) }
	return nil
}

func objectExists(ctx context.Context, conn migrationConn, kind, name string) (bool, error) {
	var count int
	err := conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM sqlite_master WHERE type=? AND name=?", kind, name).Scan(&count)
	return count != 0, err
}

func userTableCount(ctx context.Context, conn migrationConn) (int, error) {
	var count int
	err := conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%'").Scan(&count)
	return count, err
}

func userTableCountExceptMigrations(ctx context.Context, conn migrationConn) (int, error) {
	var count int
	err := conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' AND name!='schema_migrations'").Scan(&count)
	return count, err
}

func validateSchema(ctx context.Context, conn migrationConn) error {
	required := []struct{ kind, name string }{
		{"table", "schema_migrations"}, {"table", "sessions"}, {"table", "events"},
		{"table", "event_payloads"}, {"table", "events_fts"},
		{"index", "idx_sessions_proto_start"}, {"index", "idx_events_sess_id"},
		{"index", "idx_events_created_id"}, {"index", "idx_events_sess_req"},
		{"index", "idx_events_sess_err"}, {"index", "idx_events_sess_dir"},
		{"view", "v_events_readable"}, {"view", "v_session_stats"}, {"view", "v_recent_errors"},
		{"trigger", "trg_events_fts_ai"}, {"trigger", "trg_events_fts_ad"},
		{"trigger", "trg_events_fts_au"}, {"trigger", "trg_events_session_cnt"},
	}
	for _, item := range required {
		ok, err := objectExists(ctx, conn, item.kind, item.name)
		if err != nil { return err }
		if !ok { return fmt.Errorf("%w: missing %s %s", ErrInvalidSchema, item.kind, item.name) }
	}
	for table, columns := range map[string][]string{
		"schema_migrations": {"version", "applied_at"},
		"sessions": {"id", "session_uid", "protocol", "target", "config_json", "started_at", "ended_at", "total_frames", "error_frames"},
		"events": {"id", "session_id", "request_id", "direction", "status", "created_at", "rtt_us", "payload_len", "summary", "meta_json"},
		"event_payloads": {"event_id", "raw_bytes"},
	} {
		have, err := tableColumns(ctx, conn, table)
		if err != nil { return err }
		for _, column := range columns {
			if !have[column] { return fmt.Errorf("%w: %s.%s is missing", ErrInvalidSchema, table, column) }
		}
	}
	var version int64
	if err := conn.QueryRowContext(ctx, "SELECT MAX(version) FROM schema_migrations").Scan(&version); err != nil {
		return fmt.Errorf("%w: read current version: %v", ErrInvalidSchema, err)
	}
	if version != SchemaVersion { return fmt.Errorf("%w: current version %d, expected %d", ErrInvalidSchema, version, SchemaVersion) }
	var ddl string
	if err := conn.QueryRowContext(ctx, "SELECT sql FROM sqlite_master WHERE type='table' AND name='events'").Scan(&ddl); err != nil {
		return fmt.Errorf("%w: inspect events table: %v", ErrInvalidSchema, err)
	}
	if !strings.Contains(strings.ToUpper(ddl), "STRICT") { return fmt.Errorf("%w: events table is not STRICT", ErrInvalidSchema) }
	return nil
}

func tableColumns(ctx context.Context, conn migrationConn, table string) (map[string]bool, error) {
	rows, err := conn.QueryContext(ctx, "PRAGMA table_info("+table+")")
	if err != nil { return nil, err }
	defer rows.Close()
	have := make(map[string]bool)
	for rows.Next() {
		var cid, notNull, primaryKey int
		var name, dataType string
		var defaultValue sql.NullString
		if err := rows.Scan(&cid, &name, &dataType, &notNull, &defaultValue, &primaryKey); err != nil { return nil, err }
		have[name] = true
	}
	return have, rows.Err()
}
