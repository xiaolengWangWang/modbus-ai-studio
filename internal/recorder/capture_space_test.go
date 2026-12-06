package recorder

import (
 "database/sql"
 "errors"
 "path/filepath"
 "testing"
 "time"
 "modbus-ai-studio/internal/modbus"
 "modbus-ai-studio/internal/transport"
)
func TestLowPriorityCaptureBudgetPreservesProtocolAndGaps(t *testing.T){
 t.Setenv("MODBUS_LOW_PRIORITY_NETWORK","1")
 t.Setenv("MODBUS_EVIDENCE_BUDGET_BYTES","1")
 t.Setenv("MODBUS_ERROR_AUTO","0")
 root:=filepath.Join(t.TempDir(),"packets.sqlite3")
 r,err:=Open(root);if err!=nil{t.Fatal(err)}
 sid,err:=r.StartSession(modbus.ModeTCP,"sim",1);if err!=nil{t.Fatal(err)}
 for range 3{if err:=r.Capture(sid,"fixture",transport.CaptureRecord{Layer:"NETWORK",LinkType:1,OriginalLength:1,Raw:[]byte{1}});!errors.Is(err,ErrCaptureSpace){t.Fatalf("space gate %v",err)}}
 if err:=r.Capture(sid,"fixture",transport.CaptureRecord{Layer:"STATUS",Detail:"still captured"});err!=nil{t.Fatal(err)}
 if err:=r.Record(sid,modbus.Packet{Time:time.Now(),Mode:modbus.ModeTCP,Dir:modbus.DirRX,Status:modbus.StatusSuccess,Raw:[]byte{1}});err!=nil{t.Fatal(err)}
 if err:=r.Close();err!=nil{t.Fatal(err)}
 if r.RejectedSpace.Load()!=3||r.Accepted.Load()!=2||r.Committed.Load()!=2||r.RejectedFull.Load()!=0{t.Fatal("accounting mismatch")}
 gaps,err:=r.CaptureGaps();if err!=nil||len(gaps)!=1||gaps[0].Reason!="SPACE_BUDGET"||gaps[0].Count!=3{t.Fatalf("gaps %+v %v",gaps,err)}
}
func TestGapConstraintMigrationPreservesRowsAndReplay(t *testing.T){
 root:=filepath.Join(t.TempDir(),"packets.sqlite3")
 r:=&Recorder{root:root}
 db,err:=sql.Open(driverName,fileURI(r.catalogPath()));if err!=nil{t.Fatal(err)}
 if _,err:=db.Exec("CREATE TABLE capture_gap_ledger(gap_uid TEXT PRIMARY KEY,observed_at_ms INTEGER NOT NULL,reason TEXT NOT NULL CHECK(reason IN ('QUEUE_FULL','WRITE_FAILED','UNCOMMITTED','COMMIT_UNKNOWN')),affected_count INTEGER NOT NULL CHECK(affected_count>0)) STRICT");err!=nil{t.Fatal(err)}
 if _,err:=db.Exec("INSERT INTO capture_gap_ledger VALUES('oldUID00000000001',123,'QUEUE_FULL',3)");err!=nil{t.Fatal(err)}
 if err:=db.Close();err!=nil{t.Fatal(err)}
 r.captureGaps.spaceLow.Add(2);r.flushCaptureGaps()
 gaps,err:=r.CaptureGaps();if err!=nil||len(gaps)!=2{t.Fatalf("gaps %+v %v",gaps,err)}
 if gaps[0].Reason!="QUEUE_FULL"||gaps[0].Count!=3||gaps[1].Reason!="SPACE_LOW"||gaps[1].Count!=2{t.Fatalf("gaps %+v",gaps)}
 if err:=r.emergencyCaptureGaps([]CaptureGap{{UID:"spaceUID000000001",ObservedAtMS:456,Reason:"SPACE_UNKNOWN",Count:4}});err!=nil{t.Fatal(err)}
 paths,err:=filepath.Glob(root+".capture-gaps-*.jsonl");if err!=nil||len(paths)!=1{t.Fatalf("paths %v %v",paths,err)}
 rep,err:=ReplayCaptureGapFile(root,paths[0]);if err!=nil||rep.Inserted!=1{t.Fatalf("replay %+v %v",rep,err)}
 rep,err=ReplayCaptureGapFile(root,paths[0]);if err!=nil||rep.AlreadyPresent!=1{t.Fatalf("repeat %+v %v",rep,err)}
}
