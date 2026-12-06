package recorder

import (
 "context"
 "database/sql"
 "path/filepath"
 "testing"
 "time"
 "modbus-ai-studio/internal/modbus"
)
func TestPassiveEvidenceCheckpointKeepsFullAndReader(t *testing.T){
 ctx:=context.Background()
 s,err:=openEVRStore(filepath.Join(t.TempDir(),"packets.sqlite3"));if err!=nil{t.Fatal(err)};defer s.db.Close()
 db,err:=sql.Open(driverName,fileURI(filepath.Join(s.dir,"index.sqlite"))+"?mode=rw&_pragma=busy_timeout(0)&_pragma=synchronous(FULL)");if err!=nil{t.Fatal(err)};defer db.Close()
 reader,err:=db.BeginTx(ctx,nil);if err!=nil{t.Fatal(err)};defer reader.Rollback()
 var n int
 if err:=reader.QueryRow("SELECT count(*) FROM evr_records").Scan(&n);err!=nil||n!=0{t.Fatalf("initial %d %v",n,err)}
 if err:=s.write(ctx,[]item{{session:1,evidenceUID:newEvidenceUID(),p:modbus.Packet{Time:time.Now(),Dir:modbus.DirRX,Raw:[]byte{1}}}});err!=nil{t.Fatal(err)}
 // Use a third connection: db's transaction pins a snapshot.
 check,err:=sql.Open(driverName,fileURI(filepath.Join(s.dir,"index.sqlite"))+"?mode=rw&_pragma=busy_timeout(0)&_pragma=synchronous(FULL)");if err!=nil{t.Fatal(err)};defer check.Close()
 if err:=s.passiveCheckpoint(ctx,check);err!=nil{t.Fatal(err)}
 if s.checkpointCount.Load()!=1||s.checkpointBusy.Load()!=1{t.Fatal("pinned snapshot not reported")}
 if err:=reader.QueryRow("SELECT count(*) FROM evr_records").Scan(&n);err!=nil||n!=0{t.Fatalf("snapshot changed %d %v",n,err)}
 if err:=reader.Rollback();err!=nil{t.Fatal(err)}
 if err:=s.passiveCheckpoint(ctx,check);err!=nil{t.Fatal(err)}
 if err:=s.db.QueryRow("PRAGMA synchronous").Scan(&n);err!=nil||n!=2{t.Fatalf("writer durability changed %d %v",n,err)}
 if err:=s.db.QueryRow("SELECT count(*) FROM evr_records").Scan(&n);err!=nil||n!=1{t.Fatalf("lost index %d %v",n,err)}
}

func TestPassiveCheckpointDistinguishesNoWALFromNoWork(t *testing.T){
 ctx:=context.Background()
 dir:=t.TempDir()
 // A fresh connection may not yet have opened the WAL.
 s,err:=openEVRStore(filepath.Join(dir,"packets.sqlite3"));if err!=nil{t.Fatal(err)};defer s.db.Close()
 db,err:=sql.Open(driverName,fileURI(filepath.Join(s.dir,"index.sqlite"))+"?mode=rw&_pragma=busy_timeout(0)&_pragma=synchronous(FULL)");if err!=nil{t.Fatal(err)};defer db.Close()
 if err:=s.passiveCheckpoint(ctx,db);err!=nil{t.Fatal(err)}
 // An actual rollback-journal database must still be rejected.
 nonWAL,err:=sql.Open(driverName,fileURI(filepath.Join(dir,"rollback.sqlite"))+"?_pragma=journal_mode(DELETE)");if err!=nil{t.Fatal(err)};defer nonWAL.Close()
 if _,err:=nonWAL.Exec("CREATE TABLE fixture(id INTEGER)");err!=nil{t.Fatal(err)}
 if err:=s.passiveCheckpoint(ctx,nonWAL);err==nil{t.Fatal("accepted non-WAL database")}
}

func TestCheckpointSchedulingUsesProgressAndRetry(t *testing.T){
 for _,tc:=range []struct{since time.Duration;commits int64;incomplete,want bool}{
  {20*time.Second,0,false,false},{2*time.Second,64,false,false},
  {4*time.Second,32,false,true},{4*time.Second,1,false,false},
  {10*time.Second,1,false,true},{10*time.Second,0,true,true},
 }{if got:=checkpointDue(tc.since,tc.commits,tc.incomplete);got!=tc.want{t.Fatalf("schedule %+v got %v",tc,got)}}
}
