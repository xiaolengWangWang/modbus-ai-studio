package v16

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

func TestAuditAppendBatch(t *testing.T) {
	ctx:=context.Background()
	s,err:=OpenUnifiedDB(ctx,filepath.Join(t.TempDir(),"events.sqlite3"),ProfileDesktop)
	if err!=nil { t.Fatal(err) }
	defer s.Close()
	session:=Session{UID:"modbus-test",Target:"test",StartedAt:100}
	if err := s.AppendBatch(ctx, session, []Event{
		{Direction: "TX", CreatedAt: 101, Raw: []byte{1, 2}},
		{Direction: "RX", CreatedAt: 102, Raw: []byte{3}, Status: "TIMEOUT"},
		{Direction: "RX", CreatedAt: 103},
	}); err != nil {
		t.Fatal(err)
	}
	bad:=session;bad.Target="different"
	if err:=s.AppendBatch(ctx,bad,[]Event{{Direction:"RX",CreatedAt:103}});err==nil { t.Fatal("session mismatch accepted") }
	if err:=s.AppendBatch(ctx,session,[]Event{{Direction:"TX",CreatedAt:104},{Direction:"invalid",CreatedAt:105}});err==nil { t.Fatal("invalid batch accepted") }
	if _, err := s.writer.ExecContext(ctx, `CREATE TRIGGER test_reject_payload
		BEFORE INSERT ON event_payloads WHEN hex(NEW.raw_bytes)='FF'
		BEGIN SELECT RAISE(ABORT, 'test payload rejected'); END`); err != nil {
		t.Fatal(err)
	}
	if err := s.AppendBatch(ctx, session, []Event{
		{Direction: "RX", CreatedAt: 106, Raw: []byte{4}},
		{Direction: "RX", CreatedAt: 107, Raw: []byte{0xff}},
	}); err == nil {
		t.Fatal("payload failure accepted")
	}
	if err:=s.WithRead(ctx,func(ctx context.Context,c *sql.Conn)error{
		var events,payloads,total,failed int
		if err:=c.QueryRowContext(ctx,"SELECT COUNT(*) FROM events").Scan(&events);err!=nil{return err}
		if err:=c.QueryRowContext(ctx,"SELECT COUNT(*) FROM event_payloads").Scan(&payloads);err!=nil{return err}
		if err:=c.QueryRowContext(ctx,"SELECT total_frames,error_frames FROM sessions WHERE session_uid=?",session.UID).Scan(&total,&failed);err!=nil{return err}
		if events!=3 || payloads!=2 || total!=3 || failed!=1 { t.Errorf("events=%d payloads=%d total=%d failed=%d",events,payloads,total,failed) }
		var associated, withoutPayload int
		if err := c.QueryRowContext(ctx, `SELECT count(*) FROM events e
			JOIN event_payloads p ON p.event_id=e.id
			WHERE (e.created_at=101 AND hex(p.raw_bytes)='0102')
			   OR (e.created_at=102 AND hex(p.raw_bytes)='03')`).Scan(&associated); err != nil {
			return err
		}
		if err := c.QueryRowContext(ctx, `SELECT count(*) FROM events e
			LEFT JOIN event_payloads p ON p.event_id=e.id
			WHERE e.created_at=103 AND p.event_id IS NULL`).Scan(&withoutPayload); err != nil {
			return err
		}
		if associated != 2 || withoutPayload != 1 {
			t.Errorf("associated=%d without_payload=%d", associated, withoutPayload)
		}
		return nil
	});err!=nil {t.Fatal(err)}
}
