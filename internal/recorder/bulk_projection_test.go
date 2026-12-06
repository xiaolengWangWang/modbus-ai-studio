package recorder

import (
 "bytes"
 "context"
 "path/filepath"
 "testing"
 "time"
 "modbus-ai-studio/internal/modbus"
)

func TestBulkLiveProjectionPayloadMappingAndArchiveSearch(t *testing.T){
 ctx:=context.Background();dir:=t.TempDir()
 path:=filepath.Join(dir,"packets.sqlite3")
 r,err:=Open(path);if err!=nil{t.Fatal(err)};defer r.Close()
 sid,err:=r.StartSession(modbus.ModeTCP,"sim",1);if err!=nil{t.Fatal(err)}
 const count=137
 batch:=make([]item,count)
 for i:=range batch{
  p:=modbus.Packet{Time:time.Now(),RequestID:uint64(i+1),Mode:modbus.ModeTCP,Dir:modbus.DirRX,Slave:1,TxID:uint16(i),Function:3,Status:modbus.StatusSuccess,Raw:[]byte{byte(i),byte(i+1)},RTT:time.Microsecond}
  if i%3==0{p.ControlCommand=true}
  batch[i]=item{session:sid,p:p}
 }
 if err:=r.insert(batch);err!=nil{t.Fatal(err)}
 v,err:=OpenEventVolume(path);if err!=nil{t.Fatal(err)};defer v.Close()
 events,err:=v.SearchEventsFTS(ctx,UnifiedFilter{Limit:500},"FC03");if err!=nil||len(events)!=count{t.Fatalf("events %d %v",len(events),err)}
 for i,e:=range events{
  // The ID allocator assigns ascending IDs in input order; payload lookup uses source keys.
  want:=batch[count-1-i].p.Raw
  got,err:=v.GetEventPayload(ctx,v.ID,e.ID);if err!=nil||!bytes.Equal(want,got){t.Fatalf("payload %d: got %x want %x %v",i,got,want,err)}
  if e.Raw!=nil{t.Fatal("hot row contains raw payload")}
 }
 archive:=filepath.Join(dir,"snapshot.tar.gz")
 a,err:=CreateSnapshotArchive(ctx,path,archive);if err!=nil{t.Fatal(err)}
 cache,err:=NewRestoreCache(dir);if err!=nil{t.Fatal(err)};defer cache.Close()
 id,found,err:=cache.SearchArchiveEvents(ctx,archive,a.SHA256,UnifiedFilter{Limit:500},"FC03")
 if err!=nil||id!=v.ID||len(found)!=count{t.Fatalf("archive search %s %d %v",id,len(found),err)}
}
