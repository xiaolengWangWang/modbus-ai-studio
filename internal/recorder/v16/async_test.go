package v16

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
)

func TestAsyncWriterFlushAndCopy(t *testing.T) {
	ctx:=context.Background()
	s,err:=OpenUnifiedDB(ctx,filepath.Join(t.TempDir(),"events.sqlite3"),ProfileDesktop)
	if err!=nil {t.Fatal(err)}
	defer s.Close()
	w,err:=NewAsyncWriter(s);if err!=nil {t.Fatal(err)}
	session:=Session{UID:"async",Target:"test",StartedAt:1}
	raw:=[]byte{1,2,3}
	for i:=0;i<101;i++ {if err:=w.Enqueue(session,Event{Direction:"RX",CreatedAt:int64(i+2),Raw:raw});err!=nil {t.Fatal(err)}}
	raw[0]=9
	if err:=w.Close();err!=nil {t.Fatal(err)}
	if err:=w.Enqueue(session,Event{});!errors.Is(err,ErrQueueClosed) {t.Fatal(err)}
	if err:=s.WithRead(ctx,func(ctx context.Context,c *sql.Conn)error{
		var n int
		if err:=c.QueryRowContext(ctx,"SELECT COUNT(*) FROM event_payloads WHERE hex(raw_bytes)='010203'").Scan(&n);err!=nil{return err}
		if n!=101 {t.Errorf("stored %d original payloads",n)}
		return nil
	});err!=nil {t.Fatal(err)}
}

func TestAsyncWriterFailureRetainsWithoutReplay(t *testing.T) {
	s,err:=OpenUnifiedDB(context.Background(),filepath.Join(t.TempDir(),"events.sqlite3"),ProfileDesktop)
	if err!=nil {t.Fatal(err)}
	defer s.Close()
	w,err:=NewAsyncWriter(s);if err!=nil {t.Fatal(err)}
	if err:=w.Enqueue(Session{UID:"bad",StartedAt:1},Event{Direction:"invalid",CreatedAt:2});err!=nil {t.Fatal(err)}
	if err:=w.Close();err==nil {t.Fatal("failure hidden")}
	if len(w.RetainedEvents())!=1 || w.Stats().Pending!=1 {t.Fatal("failed event lost")}
}
