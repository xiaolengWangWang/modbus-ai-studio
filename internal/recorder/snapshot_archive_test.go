package recorder

import (
 "context"
 "os"
 "path/filepath"
 "testing"
 "modbus-ai-studio/internal/modbus"
)

func TestSnapshotArchiveRoundTripAndTamper(t *testing.T){
 ctx:=context.Background();dir:=t.TempDir()
 source:=filepath.Join(dir,"packets.sqlite3");archive:=filepath.Join(dir,"archive.tar.gz");restored:=filepath.Join(dir,"restored.sqlite3")
 r,err:=Open(source);if err!=nil{t.Fatal(err)};defer r.Close()
 id,err:=r.StartSession(modbus.ModeTCP,"local",1);if err!=nil{t.Fatal(err)}
 if err:=r.Log(id,Event{Kind:EventReadFail,Detail:"snapshot test",TX:[]byte{1,2,3}});err!=nil{t.Fatal(err)}
 a,err:=CreateSnapshotArchive(ctx,source,archive);if err!=nil{t.Fatal(err)}
 if a.Manifest.Counts["events"]!=1{t.Fatalf("counts: %+v",a)}
 if _,err:=RestoreSnapshotArchive(ctx,archive,a.SHA256,restored);err!=nil{t.Fatal(err)}
 db,err:=readDatabase(restored);if err!=nil{t.Fatal(err)};defer db.Close()
 var detail string
 if err:=db.QueryRow("SELECT detail FROM events").Scan(&detail);err!=nil||detail!="snapshot test"{t.Fatalf("detail %q %v",detail,err)}
 if _,err:=RestoreSnapshotArchive(ctx,archive,a.SHA256,restored);err==nil{t.Fatal("overwrote destination")}
 data,err:=os.ReadFile(archive);if err!=nil{t.Fatal(err)};data[len(data)/2]^=1
 corrupt:=filepath.Join(dir,"corrupt.tar.gz");if err:=os.WriteFile(corrupt,data,0600);err!=nil{t.Fatal(err)}
 dst:=filepath.Join(dir,"bad.sqlite3")
 if _,err:=RestoreSnapshotArchive(ctx,corrupt,a.SHA256,dst);err==nil{t.Fatal("tampered archive accepted")}
 if _,err:=os.Stat(dst);!os.IsNotExist(err){t.Fatal("failed restore published a file")}
 if _,err:=os.Stat(source);err!=nil{t.Fatal("source disappeared")}
}
