package recorder

import (
 "context"
 "path/filepath"
 "strings"
 "testing"
 "time"
 "modbus-ai-studio/internal/modbus"
)

func TestSnapshotAndLiveJointSearch(t *testing.T){
 ctx:=context.Background()
 r,err:=Open(filepath.Join(t.TempDir(),"packets.sqlite3"));if err!=nil{t.Fatal(err)};defer r.Close()
 id,err:=r.StartSession(modbus.ModeTCP,"sim",1);if err!=nil{t.Fatal(err)}
 at:=time.Now()
 if err:=r.Log(id,Event{Time:at,Kind:EventReadFail,Detail:"joint old"});err!=nil{t.Fatal(err)}
 r.dbMu.Lock();err=r.rotateLocked();r.dbMu.Unlock();if err!=nil{t.Fatal(err)}
 archives,err:=r.ArchivePendingSnapshots(ctx,1);if err!=nil||len(archives)!=1{t.Fatalf("archive %+v %v",archives,err)}
 if err:=r.Log(id,Event{Time:at.Add(time.Second),Kind:EventReadFail,Detail:"joint new"});err!=nil{t.Fatal(err)}
 f:=UnifiedFilter{Limit:1}
 page,err:=r.SearchHistoryWithSnapshots(ctx,f,"joint",nil);if err!=nil||len(page.Events)!=1||page.Next==nil{t.Fatalf("first %+v %v",page,err)}
 if page.Events[0].Summary!="joint new"{t.Fatal("wrong first row")}
 files,err:=r.Files();if err!=nil{t.Fatal(err)}
 if _,err:=SearchEventVolumes(ctx,files,f,"joint",page.Next);err==nil{t.Fatal("snapshot cursor accepted for live roster")}
 page,err=r.SearchHistoryWithSnapshots(ctx,f,"joint",page.Next)
 if err!=nil||len(page.Events)!=1||page.Next!=nil||page.Events[0].Summary!="joint old"||!strings.Contains(page.Events[0].Name,"[snapshot "){t.Fatalf("second %+v %v",page,err)}
}
