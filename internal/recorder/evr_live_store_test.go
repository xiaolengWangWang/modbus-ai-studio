package recorder

import (
 "context"
 "os"
 "path/filepath"
 "testing"
 "time"

 "modbus-ai-studio/internal/modbus"
)
func TestEVRLiveIndexAndRecovery(t *testing.T){
 t.Setenv("MODBUS_LIVE_EVR","1")
 root:=filepath.Join(t.TempDir(),"packets.sqlite3")
 r,err:=Open(root);if err!=nil{t.Fatal(err)}
 id,err:=r.StartSession(modbus.ModeTCP,"sim",1);if err!=nil{t.Fatal(err)}
 for i:=0;i<3;i++{if err:=r.Record(id,modbus.Packet{Time:time.Now(),Mode:modbus.ModeTCP,Dir:modbus.DirRX,Status:modbus.StatusSuccess,Raw:[]byte{byte(i+1)}});err!=nil{t.Fatal(err)}}
 if err:=r.Close();err!=nil{t.Fatal(err)}
 ctx:=context.Background()
 s,err:=openEVRStore(root);if err!=nil{t.Fatal(err)};defer s.db.Close()
 var n int
 if err:=s.db.QueryRow("SELECT count(*) FROM evr_records WHERE session_id=?",id).Scan(&n);err!=nil||n!=3{t.Fatalf("records %d %v",n,err)}
 if err := s.db.QueryRow("SELECT count(*) FROM evr_records WHERE session_id=? AND substr(capture_uid,15,1)='7' AND substr(capture_uid,20,1) IN ('8','9','a','b')", id).Scan(&n); err != nil || n != 3 {
  t.Fatalf("UUIDv7 records %d %v", n, err)
 }
 var indexedFiles int
 if err := s.db.QueryRow("SELECT count(*) FROM evr_files").Scan(&indexedFiles); err != nil || indexedFiles < 1 {
  t.Fatalf("indexed files %d %v", indexedFiles, err)
 }
 // Simulate file Sync before index commit, then scan original identifiers.
 file,batch,capture:=newEvidenceUID(),newEvidenceUID(),newEvidenceUID()
 path:=filepath.Join(s.dir,file.String()+".mbraw")
 f,err:=os.OpenFile(path,os.O_CREATE|os.O_EXCL|os.O_WRONLY,0600);if err!=nil{t.Fatal(err)}
 if err:=writeEvidenceBytes(f,evrHeader(s.volume,file,123));err!=nil{t.Fatal(err)}
 if err:=evrWriteBatchRecord(f,batch,capture,1,456,2,0,1,[]byte{7,8});err!=nil{t.Fatal(err)}
 if err:=f.Sync();err!=nil{t.Fatal(err)};if err:=f.Close();err!=nil{t.Fatal(err)}
 rep, err := s.recover(ctx)
 if err != nil || rep != (EVRRecoveryReport{Indexed: indexedFiles, Recovered: 1}) {
  t.Fatalf("recovery %+v %v", rep, err)
 }
 rep, err = s.recover(ctx)
 if err != nil || rep != (EVRRecoveryReport{Indexed: indexedFiles + 1}) {
  t.Fatalf("repeat %+v %v", rep, err)
 }
 if err:=s.db.QueryRow("SELECT count(*) FROM evr_records WHERE capture_uid=? AND session_id IS NULL",capture.String()).Scan(&n);err!=nil||n!=1{t.Fatalf("orphan %d %v",n,err)}
 if err:=os.Remove(path);err!=nil{t.Fatal(err)}
 rep,err=s.recover(ctx);if err!=nil||rep.Quarantined!=1{t.Fatalf("missing %+v %v",rep,err)}
}
func TestEVRPartialBatchRecoveryPreservesPrefix(t *testing.T){
 s,err:=openEVRStore(filepath.Join(t.TempDir(),"packets.sqlite3"));if err!=nil{t.Fatal(err)};defer s.db.Close()
 file,batch:=newEvidenceUID(),newEvidenceUID()
 path:=filepath.Join(s.dir,file.String()+".mbraw")
 f,err:=os.Create(path);if err!=nil{t.Fatal(err)}
 if err:=writeEvidenceBytes(f,evrHeader(s.volume,file,123));err!=nil{t.Fatal(err)}
 if err:=evrWriteBatchRecord(f,batch,newEvidenceUID(),1,456,1,0,2,[]byte{7});err!=nil{t.Fatal(err)}
 if err:=f.Close();err!=nil{t.Fatal(err)}
 before,err:=os.Stat(path);if err!=nil{t.Fatal(err)}
 rep,err:=s.recover(context.Background());if err!=nil||rep.Partial!=1{t.Fatalf("partial %+v %v",rep,err)}
 var n int
 if err:=s.db.QueryRow("SELECT count(*) FROM evr_integrity_issues WHERE missing_records=1").Scan(&n);err!=nil||n!=1{t.Fatalf("gap %d %v",n,err)}
 after,err:=os.Stat(path);if err!=nil||after.Size()!=before.Size(){t.Fatal("partial modified")}
}
