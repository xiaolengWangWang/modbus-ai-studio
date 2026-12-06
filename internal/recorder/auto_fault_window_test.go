package recorder

import (
 "context"
 "path/filepath"
 "testing"
 "time"
 "modbus-ai-studio/internal/modbus"
)
func TestErrorAutoWindowPersistsAndFinalizes(t *testing.T){
 t.Setenv("MODBUS_LIVE_EVR","1");t.Setenv("MODBUS_ERROR_AUTO","1")
 root:=filepath.Join(t.TempDir(),"packets.sqlite3")
 r,err:=Open(root);if err!=nil{t.Fatal(err)}
 sid,err:=r.StartSession(modbus.ModeTCP,"sim",1);if err!=nil{t.Fatal(err)}
 at:=time.Now().Add(-time.Minute)
 for _,delta:=range []time.Duration{-31*time.Second,-30*time.Second,0,10*time.Second,11*time.Second}{
  if err:=r.Record(sid,modbus.Packet{Time:at.Add(delta),Mode:modbus.ModeTCP,Dir:modbus.DirRX,Status:modbus.StatusSuccess,Raw:[]byte{1,2,3}});err!=nil{t.Fatal(err)}
 }
 if err:=r.Log(sid,Event{Time:at,Kind:EventReadFail,Detail:"trigger"});err!=nil{t.Fatal(err)}
 if err:=r.Log(sid,Event{Time:at.Add(time.Second),Kind:EventReadFail,Detail:"coalesce"});err!=nil{t.Fatal(err)}
 future:=time.Now()
 if err:=r.Log(sid,Event{Time:future,Kind:EventDisconnect});err!=nil{t.Fatal(err)}
 if err:=r.Close();err!=nil{t.Fatal(err)}
 s,err:=openEVRStore(root);if err!=nil{t.Fatal(err)};defer s.db.Close()
 var n int
 if err:=s.db.QueryRow("SELECT evidence_count FROM frozen_fault_windows WHERE anchor_ns=?",at.UnixNano()).Scan(&n);err!=nil||n!=3{t.Fatalf("refs %d %v",n,err)}
 if err:=s.db.QueryRow("SELECT count(*) FROM pending_fault_windows").Scan(&n);err!=nil||n!=1{t.Fatalf("pending %d %v",n,err)}
 if err:=s.finalizeFaults(context.Background(),future.Add(11*time.Second));err!=nil{t.Fatal(err)}
 if err:=s.finalizeFaults(context.Background(),future.Add(11*time.Second));err!=nil{t.Fatal(err)}
 if err:=s.db.QueryRow("SELECT count(*) FROM frozen_fault_windows").Scan(&n);err!=nil||n!=2{t.Fatalf("windows %d %v",n,err)}
 if err:=s.db.QueryRow("SELECT count(*) FROM pending_fault_windows").Scan(&n);err!=nil||n!=0{t.Fatalf("pending %d %v",n,err)}
}
