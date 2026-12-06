package recorder

import (
 "context"
 "path/filepath"
 "testing"
 "time"
 "modbus-ai-studio/internal/modbus"
)

func TestBackfillAndNonReusedLiveIDs(t *testing.T){
 ctx:=context.Background();path:=filepath.Join(t.TempDir(),"packets.sqlite3")
 r,err:=Open(path);if err!=nil{t.Fatal(err)}
 sid,err:=r.StartSession(modbus.ModeTCP,"sim",1);if err!=nil{t.Fatal(err)}
 p:=modbus.Packet{Time:time.Now(),Mode:modbus.ModeTCP,Dir:modbus.DirRX,Status:modbus.StatusSuccess,Function:3,Raw:[]byte{1,2,3}}
 if err:=r.insert([]item{{session:sid,p:p}});err!=nil{t.Fatal(err)}
 if err:=r.Log(sid,Event{Kind:EventReadFail,Detail:"historical timeout"});err!=nil{t.Fatal(err)}
 var old int64
 if err:=r.db.QueryRow("SELECT max(id) FROM live_events").Scan(&old);err!=nil{t.Fatal(err)}
 // Simulate missing historical projections, not deletion of original rows.
 if _,err:=r.db.Exec("DELETE FROM live_events");err!=nil{t.Fatal(err)}
 if err:=r.Close();err!=nil{t.Fatal(err)}
 for _,want:=range []int{1,1,0}{
  n,err:=BackfillVolume(ctx,path,1);if err!=nil||n!=want{t.Fatalf("backfill=%d want=%d err=%v",n,want,err)}
 }
 v,err:=OpenEventVolume(path);if err!=nil{t.Fatal(err)};defer v.Close()
 all,err:=v.QueryEventsCursor(ctx,UnifiedFilter{});if err!=nil||len(all)!=2{t.Fatalf("events %+v %v",all,err)}
 for _,e:=range all{if e.ID<=old{t.Fatal("event id reused")}}
 found,err:=v.SearchEventsFTS(ctx,UnifiedFilter{},"FC03");if err!=nil||len(found)!=1{t.Fatalf("fts %+v %v",found,err)}
 raw,err:=v.GetEventPayload(ctx,v.ID,found[0].ID);if err!=nil||len(raw)!=3{t.Fatalf("raw %x %v",raw,err)}
 older,err:=v.QueryEventsCursor(ctx,UnifiedFilter{Cursor:UnifiedCursor{VolumeID:v.ID,EventID:all[0].ID}});if err!=nil||len(older)!=1||older[0].ID!=all[1].ID{t.Fatalf("cursor %+v %v",older,err)}
}
