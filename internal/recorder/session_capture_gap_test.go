package recorder

import (
 "path/filepath"
 "testing"
 "time"
 "modbus-ai-studio/internal/transport"
)
func TestSessionGapAttributionAndBoundedOverflow(t *testing.T){
 r,err:=open(filepath.Join(t.TempDir(),"packets.sqlite3"),false,1);if err!=nil{t.Fatal(err)}
 defer r.Close()
 // Keep the capture slot full so all supplied observations are rejected.
 r.captureSlots<-struct{}{}
 for i:=int64(1);i<=captureGapKeyLimit+3;i++{
  if err:=r.Capture(i,"fixture",transport.CaptureRecord{Layer:"NETWORK"});err!=ErrQueueFull{t.Fatalf("capture %v",err)}
 }
 if err:=r.Capture(1,"fixture",transport.CaptureRecord{Layer:"NETWORK"});err!=ErrQueueFull{t.Fatal(err)}
 <-r.captureSlots
 if err:=r.Close();err!=nil{t.Fatal(err)}
 rows,err:=r.CaptureGaps();if err!=nil{t.Fatal(err)}
 var total,unknown int64
 for _,g:=range rows{
  total+=g.Count
  if g.SessionID==0{unknown+=g.Count}else if g.FirstObservedMS<=0||g.LastObservedMS<g.FirstObservedMS{t.Fatalf("bad observed times %+v",g)}
 }
 // Tick could drain the map during the fixture; total is invariant.
 if total!=captureGapKeyLimit+4||unknown>3{t.Fatalf("total %d unknown %d",total,unknown)}
 rows,err=r.CaptureGapsForSession(1);if err!=nil{t.Fatal(err)}
 total=0
 for _,g:=range rows{total+=g.Count;if g.SessionID!=1{t.Fatal("wrong session")}}
 if total!=2{t.Fatalf("session count %d",total)}
}
func TestSessionGapEmergencyReplayRetainsAttribution(t *testing.T){
 root:=filepath.Join(t.TempDir(),"packets.sqlite3")
 r:=&Recorder{root:root}
 at:=time.Now().UnixMilli()
 gap:=CaptureGap{UID:"sessionGap00000001",ObservedAtMS:at,Reason:"SPACE_LOW",Count:4,SessionID:42,FirstObservedMS:at-2,LastObservedMS:at}
 if err:=r.emergencyCaptureGaps([]CaptureGap{gap});err!=nil{t.Fatal(err)}
 paths,err:=filepath.Glob(root+".capture-gaps-*.jsonl");if err!=nil||len(paths)!=1{t.Fatalf("paths %v %v",paths,err)}
 if a,err:=ReplayCaptureGapFile(root,paths[0]);err!=nil||a.Inserted!=1{t.Fatalf("replay %+v %v",a,err)}
 if a,err:=ReplayCaptureGapFile(root,paths[0]);err!=nil||a.AlreadyPresent!=1{t.Fatalf("repeat %+v %v",a,err)}
 rows,err:=r.CaptureGapsForSession(42);if err!=nil||len(rows)!=1||rows[0]!=gap{t.Fatalf("rows %+v %v",rows,err)}
}
