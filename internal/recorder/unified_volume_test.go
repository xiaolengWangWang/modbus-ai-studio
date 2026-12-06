package recorder

import (
 "bytes"
 "context"
 "database/sql"
 "path/filepath"
 "testing"
 "time"
 "modbus-ai-studio/internal/modbus"
)

func TestUnifiedExportQueriesFTSAndViews(t *testing.T){
 ctx:=context.Background()
 dir:=t.TempDir();source:=filepath.Join(dir,"legacy.sqlite3");dst:=filepath.Join(dir,"unified.sqlite3")
 r,err:=Open(source);if err!=nil{t.Fatal(err)}
 sid,err:=r.StartSession(modbus.ModeTCP,"simulator",1);if err!=nil{t.Fatal(err)}
 raw:=modbus.EncodeADU(modbus.ModeTCP,1,1,[]byte{3,2,0,42})
 if err:=r.Record(sid,modbus.Packet{Time:time.Now(),Mode:modbus.ModeTCP,Dir:modbus.DirRX,Slave:1,TxID:1,Function:3,RequestID:1,Status:modbus.StatusSuccess,RTT:42*time.Microsecond,Raw:raw});err!=nil{t.Fatal(err)}
 if err:=r.Log(sid,Event{Kind:EventReadFail,Detail:"unique timeout diagnosis",TX:[]byte{1,2},RX:[]byte{3}});err!=nil{t.Fatal(err)}
 if err:=r.Close();err!=nil{t.Fatal(err)}
 if err:=ExportUnifiedVolume(ctx,source,dst);err!=nil{t.Fatal(err)}
 if err:=ExportUnifiedVolume(ctx,source,dst);err==nil{t.Fatal("must not replace existing export")}
 v,err:=OpenUnifiedVolume(dst);if err!=nil{t.Fatal(err)};defer v.Close()
 found,err:=v.SearchEventsFTS(ctx,UnifiedFilter{},"timeout");if err!=nil||len(found)!=1||found[0].Direction!="SYS"{t.Fatalf("FTS %+v %v",found,err)}
 packets,err:=v.QueryEventsCursor(ctx,UnifiedFilter{Direction:"RX"});if err!=nil||len(packets)!=1{t.Fatalf("packets %+v %v",packets,err)}
 p:=packets[0];if p.RTTUS==nil||*p.RTTUS!=42||p.Raw!=nil||p.PayloadLen!=len(raw){t.Fatalf("hot row %+v",p)}
 payload,err:=v.GetEventPayload(ctx,v.ID,p.ID);if err!=nil||!bytes.Equal(payload,raw){t.Fatalf("payload %x %v",payload,err)}
 if _,err:=v.GetEventPayload(ctx,"other",p.ID);err==nil{t.Fatal("cross-volume lookup accepted")}
 if _,err:=v.QueryEventsCursor(ctx,UnifiedFilter{Cursor:UnifiedCursor{VolumeID:"other",EventID:2}});err==nil{t.Fatal("cross-volume cursor accepted")}
 var total,bad int;var avg float64
 if err:=v.db.QueryRow("SELECT total_events,error_events,avg_rtt_us FROM v_session_stats").Scan(&total,&bad,&avg);err!=nil||total!=2||bad!=1||avg!=42{t.Fatalf("stats %d %d %f %v",total,bad,avg,err)}
 var n int
 if err:=v.db.QueryRow("SELECT count(*) FROM v_recent_errors").Scan(&n);err!=nil||n!=1{t.Fatalf("errors %d %v",n,err)}
 if err:=v.db.QueryRow("SELECT count(*) FROM v_events_readable").Scan(&n);err!=nil||n!=2{t.Fatalf("view %d %v",n,err)}
 var tx,rx []byte
 if err:=v.db.QueryRow("SELECT tx,rx FROM legacy_event_evidence").Scan(&tx,&rx);err!=nil||!bytes.Equal(tx,[]byte{1,2})||!bytes.Equal(rx,[]byte{3}){t.Fatalf("evidence %x %x %v",tx,rx,err)}
}

func TestUnifiedSchemaMeasuredZeroAndAtomicRollback(t *testing.T){
 db,err:=sql.Open(driverName,writeDSN(filepath.Join(t.TempDir(),"unified.sqlite3")));if err!=nil{t.Fatal(err)}
 defer db.Close();db.SetMaxOpenConns(1);ctx:=context.Background()
 if _,err:=db.Exec(unifiedSchema);err!=nil{t.Fatal(err)}
 tx,err:=db.BeginTx(ctx,nil);if err!=nil{t.Fatal(err)}
 if _,err:=insertUnifiedSession(ctx,tx,UnifiedSession{UID:"s",Target:"local"});err!=nil{t.Fatal(err)}
 zero:=int64(0)
 for _,e:=range []UnifiedEvent{{SessionUID:"s",Direction:"RX",RTTUS:&zero},{SessionUID:"s",Direction:"RX"}}{if _,err:=insertUnifiedEvent(ctx,tx,e);err!=nil{t.Fatal(err)}}
 if err:=tx.Commit();err!=nil{t.Fatal(err)}
 var n int;var avg float64
 if err:=db.QueryRow("SELECT count(rtt_us),avg(rtt_us) FROM events").Scan(&n,&avg);err!=nil||n!=1||avg!=0{t.Fatalf("RTT %d %f %v",n,avg,err)}
 tx,err=db.BeginTx(ctx,nil);if err!=nil{t.Fatal(err)}
 if _,err:=insertUnifiedEvent(ctx,tx,UnifiedEvent{SessionUID:"s",Direction:"RX",Raw:[]byte{1}});err!=nil{t.Fatal(err)}
 if _,err:=insertUnifiedEvent(ctx,tx,UnifiedEvent{SessionUID:"missing",Direction:"RX"});err==nil{t.Fatal("expected missing session")}
 if err:=tx.Rollback();err!=nil{t.Fatal(err)}
 if err:=db.QueryRow("SELECT count(*) FROM events").Scan(&n);err!=nil||n!=2{t.Fatalf("rollback %d %v",n,err)}
}
