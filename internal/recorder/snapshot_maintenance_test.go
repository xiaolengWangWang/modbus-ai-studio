package recorder

import (
 "context"
 "database/sql"
 "fmt"
 "os"
 "path/filepath"
 "testing"
 "modbus-ai-studio/internal/modbus"
)

func TestPendingSnapshotRegistrationAndRetention(t *testing.T){
 ctx:=context.Background();root:=filepath.Join(t.TempDir(),"packets.sqlite3")
 r,err:=Open(root);if err!=nil{t.Fatal(err)};defer r.Close()
 sid,err:=r.StartSession(modbus.ModeTCP,"local",1);if err!=nil{t.Fatal(err)}
 if err:=r.Log(sid,Event{Kind:EventReadFail,Detail:"backup evidence"});err!=nil{t.Fatal(err)}
 r.dbMu.Lock();err=r.rotateLocked();r.dbMu.Unlock();if err!=nil{t.Fatal(err)}
 got,err:=r.ArchivePendingSnapshots(ctx,1);if err!=nil||len(got)!=1{t.Fatalf("snapshot %+v %v",got,err)}
 a:=got[0]
 path:=filepath.Join(r.snapshotDir(),a.RelativePath)
 if _,err:=os.Stat(path);err!=nil{t.Fatal(err)}
 if _,err:=os.Stat(root);err!=nil{t.Fatal(err)}
 got,err=r.ArchivePendingSnapshots(ctx,1);if err!=nil||len(got)!=0{t.Fatalf("duplicate %+v %v",got,err)}
 // Simulate older verified catalog rows without deleting anything.
 for i:=1;i<=11;i++{
  fake:=a;fake.ArchiveID=fmt.Sprint(i);fake.RelativePath=fmt.Sprintf("fixture-%d.tar.gz",i);fake.SourceGeneration=int64(i);fake.VerifiedAt=int64(i)
  if ok,err:=r.registerSnapshot(ctx,fake);err!=nil||!ok{t.Fatalf("register %v %v",ok,err)}
 }
 candidates,err:=r.SnapshotRetentionCandidates();if err!=nil||len(candidates)!=2{t.Fatalf("retention %+v %v",candidates,err)}
 if _,err:=os.Stat(path);err!=nil{t.Fatal("retention deleted archive")}
}

func TestRestoreCacheBoundedAndReadOnly(t *testing.T){
 ctx:=context.Background();dir:=t.TempDir()
 r,err:=Open(filepath.Join(dir,"packets.sqlite3"));if err!=nil{t.Fatal(err)};defer r.Close()
 if _,err:=r.StartSession(modbus.ModeTCP,"local",1);err!=nil{t.Fatal(err)}
 c,err:=NewRestoreCache(dir);if err!=nil{t.Fatal(err)};defer c.Close()
 var first string
 read:=func(db *sql.DB)error{
  var n int;if err:=db.QueryRow("SELECT count(*) FROM sessions").Scan(&n);err!=nil{return err}
  if n!=1{return fmt.Errorf("session count %d",n)}
  if _,err:=db.Exec("DELETE FROM sessions");err==nil{return fmt.Errorf("cache writable")}
  return nil
 }
 for i:=0;i<4;i++{
  p:=filepath.Join(dir,fmt.Sprintf("%d.tar.gz",i))
  a,err:=CreateSnapshotArchive(ctx,r.Path(),p);if err!=nil{t.Fatal(err)}
  if i==0{first=a.SHA256}
  if err:=c.WithRead(ctx,p,a.SHA256,read);err!=nil{t.Fatal(err)}
  // Same digest can reuse cached content without opening the archive again.
  if err:=c.WithRead(ctx,"missing",a.SHA256,read);err!=nil{t.Fatal(err)}
 }
 if len(c.entries)!=3{t.Fatalf("cache size %d",len(c.entries))}
 if _,ok:=c.entries[first];ok{t.Fatal("oldest cache entry not evicted")}
}
