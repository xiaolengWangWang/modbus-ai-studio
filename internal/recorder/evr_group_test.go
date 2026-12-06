package recorder

import (
 "context"
 "path/filepath"
 "testing"
 "time"
 "modbus-ai-studio/internal/modbus"
)

func TestEVRGroupCommitPreservesSegmentLimits(t *testing.T){
 ctx:=context.Background()
 s,err:=openEVRStore(filepath.Join(t.TempDir(),"packets.sqlite3"));if err!=nil{t.Fatal(err)};defer s.db.Close()
 batch:=make([]item,evrGroupLimit)
 for i:=range batch{batch[i]=item{session:1,evidenceUID:newEvidenceUID(),p:modbus.Packet{Time:time.Now(),Dir:modbus.DirRX,Raw:[]byte{1,2,3}}}}
 before:=s.commitCount.Load()
 if err:=s.write(ctx,batch);err!=nil{t.Fatal(err)}
 if s.commitCount.Load()-before!=1{t.Fatal("expected one group commit")}
 var n,maxRows int
 if err:=s.db.QueryRow("SELECT count(*),max(record_count) FROM evr_files").Scan(&n,&maxRows);err!=nil||n!=evrGroupLimit/evrSegmentLimit||maxRows!=500{t.Fatalf("segments %d max %d: %v",n,maxRows,err)}
 if err:=s.db.QueryRow("SELECT count(*) FROM evr_records").Scan(&n);err!=nil||n!=len(batch){t.Fatalf("records %d: %v",n,err)}
 report,err:=s.recover(ctx);if err!=nil||report.Indexed!=evrGroupLimit/evrSegmentLimit||report.Quarantined!=0{t.Fatalf("recovery %+v %v",report,err)}
}
func TestEVRGroupFailureDoesNotCommitPrefix(t *testing.T){
 ctx:=context.Background()
 s,err:=openEVRStore(filepath.Join(t.TempDir(),"packets.sqlite3"));if err!=nil{t.Fatal(err)};defer s.db.Close()
 batch:=make([]item,501)
 for i:=range batch{batch[i]=item{session:1,evidenceUID:newEvidenceUID(),p:modbus.Packet{Time:time.Now(),Dir:modbus.DirRX,Raw:[]byte{1}}}}
 // A second segment's conflicting capture UID causes an index rollback.
 // The original synced evidence is retained for explicit recovery.
 batch[500].evidenceUID=batch[0].evidenceUID
 if err:=s.write(ctx,batch);err==nil{t.Fatal("expected index conflict")}
 var n int
 if err:=s.db.QueryRow("SELECT count(*) FROM evr_records").Scan(&n);err!=nil||n!=0{t.Fatalf("partial index committed: %d %v",n,err)}
 files,err:=filepath.Glob(filepath.Join(s.dir,"*.mbraw"));if err!=nil||len(files)!=2{t.Fatalf("original segments %v %v",files,err)}
}
