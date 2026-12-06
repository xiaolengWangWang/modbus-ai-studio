package recorder

import (
 "context"
 "path/filepath"
 "testing"
 "time"
 "modbus-ai-studio/internal/modbus"
 "modbus-ai-studio/internal/transport"
)
func TestFrozenFaultWindowOverlappingReferences(t *testing.T){
 t.Setenv("MODBUS_LIVE_EVR","1")
 ctx:=context.Background();root:=filepath.Join(t.TempDir(),"packets.sqlite3")
 r,err:=Open(root);if err!=nil{t.Fatal(err)}
 sid,err:=r.StartSession(modbus.ModeTCP,"sim",1);if err!=nil{t.Fatal(err)}
 anchor:=time.Now().Add(-time.Minute)
 for _,delta:=range []time.Duration{-31*time.Second,-30*time.Second,0,10*time.Second,11*time.Second}{
  if err:=r.Record(sid,modbus.Packet{Time:anchor.Add(delta),Mode:modbus.ModeTCP,Dir:modbus.DirRX,Status:modbus.StatusSuccess,Raw:[]byte{1,2,3}});err!=nil{t.Fatal(err)}
 }
 if err:=r.Capture(sid,"fixture",transport.CaptureRecord{Time:anchor,Layer:"NETWORK",LinkType:1,OriginalLength:2,Raw:[]byte{4,5}});err!=nil{t.Fatal(err)}
 if err:=r.Close();err!=nil{t.Fatal(err)}
 a,err:=FreezeFaultWindow(ctx,root,sid,anchor);if err!=nil||a.EvidenceCount!=4||a.Coverage!="UNPROVEN"{t.Fatalf("window %+v %v",a,err)}
 b,err:=FreezeFaultWindow(ctx,root,sid,anchor);if err!=nil||b.UID==a.UID{t.Fatalf("overlap %+v %v",b,err)}
 db,err:=readDatabase(root+".evidence/index.sqlite");if err!=nil{t.Fatal(err)};defer db.Close()
 var name string
 if err:=db.QueryRow("SELECT name FROM frozen_fault_refs WHERE kind='PCAPNG' LIMIT 1").Scan(&name);err!=nil{t.Fatal(err)}
 n,err:=FrozenSegmentReferences(ctx,root,name);if err!=nil||n!=2{t.Fatalf("refs %d %v",n,err)}
 if _,err:=FreezeFaultWindow(ctx,root,sid,time.Now());err==nil{t.Fatal("unfinished window accepted")}
}
