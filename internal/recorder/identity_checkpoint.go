package recorder

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// This is the legacy compatibility step, not the unified v1.6 schema.
// Keep the original IDs and payloads intact. Existing IDs are generated with
// a random process prefix; started_at disambiguates imported legacy identities.
const legacyIdentityMigration = 2026120601

func migrateIdentity(ctx context.Context, conn *sql.Conn) error {
	query := func(statement string, args ...any) (*sql.Rows, error) {
		return conn.QueryContext(ctx, statement, args...)
	}
	columns, err := queryColumns(query, "sessions")
	if err != nil {
		return err
	}
	if !columns["session_uid"] {
		if _, err := conn.ExecContext(ctx, "ALTER TABLE sessions ADD COLUMN session_uid TEXT"); err != nil {
			return err
		}
	}
	statements := []string{
		"UPDATE sessions SET session_uid = printf('modbus-legacy-%016x-%016x', id, started_at) WHERE session_uid IS NULL OR session_uid = ''",
		"CREATE UNIQUE INDEX IF NOT EXISTS sessions_uid_unique ON sessions(session_uid)",
		"CREATE TRIGGER IF NOT EXISTS sessions_fill_legacy_uid AFTER INSERT ON sessions WHEN NEW.session_uid IS NULL OR NEW.session_uid = '' BEGIN UPDATE sessions SET session_uid = printf('modbus-legacy-%016x-%016x', NEW.id, NEW.started_at) WHERE id = NEW.id; END",
		"CREATE TABLE IF NOT EXISTS schema_migrations (version INTEGER PRIMARY KEY, applied_at INTEGER NOT NULL) STRICT",
	}
	for _, stmt := range statements {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("legacy identity migration: %w", err)
		}
	}
	_, err = conn.ExecContext(ctx, "INSERT OR IGNORE INTO schema_migrations(version, applied_at) VALUES (?, ?)", legacyIdentityMigration, time.Now().UnixMilli())
	return err
}

// A successful checkpoint is necessary but not sufficient to seal a volume:
// other processes may still write to it. Never remove source files here.
func checkpointVolume(db *sql.DB) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var busy, logFrames, checkpointed int
	if err := db.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &logFrames, &checkpointed); err != nil {
		return fmt.Errorf("checkpoint pending: %w", err)
	}
	if busy != 0 || logFrames != checkpointed || logFrames < 0 {
		return fmt.Errorf("checkpoint pending: busy=%d log=%d checkpointed=%d", busy, logFrames, checkpointed)
	}
	return nil
}

// PendingCheckpoints reports old volumes requiring review. The map is an
// in-process diagnostic, not a durable archive manifest.
func (r *Recorder) PendingCheckpoints() map[string]string {
	r.dbMu.Lock()
	defer r.dbMu.Unlock()
	r.collectRotationCleanup(false)
	out := make(map[string]string, len(r.pendingCheckpoints))
	for path, reason := range r.pendingCheckpoints {
		out[path] = reason
	}
	return out
}
