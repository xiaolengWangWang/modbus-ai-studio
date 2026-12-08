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
	if err:=s.AppendBatch(ctx,session,[]Event{{Direction:"TX",CreatedAt:101,Raw:[]byte{1,2}},{Direction:"RX",CreatedAt:102,Raw:[]byte{3},Status:"TIMEOUT"}});err!=nil { t.Fatal(err) }
	bad:=session;bad.Target="different"
	if err:=s.AppendBatch(ctx,bad,[]Event{{Direction:"RX",CreatedAt:103}});err==nil { t.Fatal("session mismatch accepted") }
	if err:=s.AppendBatch(ctx,session,[]Event{{Direction:"TX",CreatedAt:104},{Direction:"invalid",CreatedAt:105}});err==nil { t.Fatal("invalid batch accepted") }
	if err:=s.WithRead(ctx,func(ctx context.Context,c *sql.Conn)error{
		var events,payloads,total,failed int
		if err:=c.QueryRowContext(ctx,"SELECT COUNT(*) FROM events").Scan(&events);err!=nil{return err}
		if err:=c.QueryRowContext(ctx,"SELECT COUNT(*) FROM event_payloads").Scan(&payloads);err!=nil{return err}
		if err:=c.QueryRowContext(ctx,"SELECT total_frames,error_frames FROM sessions WHERE session_uid=?",session.UID).Scan(&total,&failed);err!=nil{return err}
		if events!=2 || payloads!=2 || total!=2 || failed!=1 { t.Errorf("events=%d payloads=%d total=%d failed=%d",events,payloads,total,failed) }
		return nil
	});err!=nil {t.Fatal(err)}
}
