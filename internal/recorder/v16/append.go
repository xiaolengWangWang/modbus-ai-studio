package v16

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// Session contains stable correlation metadata for a Modbus recording session.
type Session struct {
	UID, Target, ConfigJSON string
	StartedAt int64
}

// Event stores a hot event row and optional cold raw payload.
type Event struct {
	RequestID, Direction, Status, Summary, MetaJSON string
	CreatedAt int64
	RTTUS *int64
	Raw []byte
}

// AppendBatch writes the session, events and payloads atomically.
// A failed commit is returned to the caller and never automatically replayed.
func (s *Store) AppendBatch(ctx context.Context, session Session, events []Event) error {
	if len(events) == 0 { return nil }
	if len(events) > 100 { return errors.New("batch exceeds 100 events") }
	if s == nil || s.writer == nil { return errors.New("SQLite store unavailable") }
	if session.UID == "" || session.StartedAt <= 0 { return errors.New("invalid session metadata") }
	if session.ConfigJSON == "" { session.ConfigJSON = "{}" }
	if !json.Valid([]byte(session.ConfigJSON)) { return errors.New("invalid session JSON") }
	var rawBytes int
	for _, e := range events {
		if e.CreatedAt <= 0 { return errors.New("invalid event timestamp") }
		if e.Direction != "TX" && e.Direction != "RX" && e.Direction != "SYS" { return errors.New("invalid event direction") }
		if e.RTTUS != nil && *e.RTTUS < 0 { return errors.New("invalid event RTT") }
		if e.MetaJSON != "" && !json.Valid([]byte(e.MetaJSON)) { return errors.New("invalid event JSON") }
		if len(e.Raw) > (16<<20)-rawBytes { return errors.New("batch raw payload exceeds 16 MiB") }
		rawBytes += len(e.Raw)
	}
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil { return err }
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "INSERT INTO sessions(session_uid,protocol,target,config_json,started_at) VALUES(?,'modbus',?,?,?) ON CONFLICT(session_uid) DO NOTHING", session.UID, session.Target, session.ConfigJSON, session.StartedAt); err != nil { return err }
	var id, started int64
	var protocol, target, config string
	if err = tx.QueryRowContext(ctx, "SELECT id,protocol,target,config_json,started_at FROM sessions WHERE session_uid=?",session.UID).Scan(&id,&protocol,&target,&config,&started); err != nil { return err }
	if protocol != "modbus" || target != session.Target || config != session.ConfigJSON || started != session.StartedAt { return errors.New("session metadata mismatch") }
	eventStmt, err := tx.PrepareContext(ctx, "INSERT INTO events(session_id,request_id,direction,status,created_at,rtt_us,payload_len,summary,meta_json) VALUES(?,?,?,?,?,?,?,?,?)")
	if err != nil { return err }
	defer eventStmt.Close()
	payloadArgs := make([]any, 0, len(events)*2)
	for i, e := range events {
		if e.Status == "" { e.Status = "SUCCESS" }
		if e.MetaJSON == "" { e.MetaJSON = "{}" }
		var rtt sql.NullInt64
		if e.RTTUS != nil { rtt = sql.NullInt64{Int64:*e.RTTUS,Valid:true} }
		res, err := eventStmt.ExecContext(ctx, id, e.RequestID, e.Direction, e.Status, e.CreatedAt, rtt, len(e.Raw), e.Summary, e.MetaJSON)
		if err != nil { return fmt.Errorf("event %d: %w", i, err) }
		eventID, err := res.LastInsertId()
		if err != nil { return err }
		if len(e.Raw) > 0 { payloadArgs = append(payloadArgs, eventID, e.Raw) }
	}
	if len(payloadArgs) > 0 {
		values := strings.TrimSuffix(strings.Repeat("(?,?),", len(payloadArgs)/2), ",")
		if _, err := tx.ExecContext(ctx, "INSERT INTO event_payloads(event_id,raw_bytes) VALUES "+values, payloadArgs...); err != nil {
			return err
		}
	}
	return tx.Commit()
}
