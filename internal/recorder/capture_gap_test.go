package recorder

import (
 "encoding/json"
 "os"
 "path/filepath"
 "testing"
 "modbus-ai-studio/internal/transport"
)
func TestCaptureGapQueueFullPersists(t *testing.T){
 r,err:=open(filepath.Join(t.TempDir(),"packets.sqlite3"),false,1);if err!=nil{t.Fatal(err)}
 defer r.Close()
 r.captureSlots<-struct{}{}
 for range 3{if err:=r.Capture(1,"fixture",transport.CaptureRecord{Layer:"NETWORK"});err!=ErrQueueFull{t.Fatalf("capture %v",err)}}
 <-r.captureSlots
 if err:=r.Close();err!=nil{t.Fatal(err)}
 gaps,err:=r.CaptureGaps();if err!=nil||len(gaps)!=1||gaps[0].Count!=3||gaps[0].Reason!="QUEUE_FULL"{t.Fatalf("gaps %+v %v",gaps,err)}
}
func TestCaptureGapEmergencyJSONL(t *testing.T){
 dir:=t.TempDir()
 r:=&Recorder{root:filepath.Join(dir,"packets.sqlite3")}
 // A directory at the catalog path makes SQLite opening fail, without
 // depending on file permission behavior of the current OS/user.
 if err:=os.Mkdir(r.catalogPath(),0700);err!=nil{t.Fatal(err)}
 r.captureGaps.full.Add(7);r.flushCaptureGaps()
 if err:=r.CaptureGapError();err!=nil{t.Fatal(err)}
 files,err:=filepath.Glob(r.root+".capture-gaps-*.jsonl");if err!=nil||len(files)!=1{t.Fatalf("files %v %v",files,err)}
 f,err:=os.Open(files[0]);if err!=nil{t.Fatal(err)};defer f.Close()
 var g CaptureGap
 if err:=json.NewDecoder(f).Decode(&g);err!=nil||g.Count!=7||g.Reason!="QUEUE_FULL"||g.UID==""{t.Fatalf("gap %+v %v",g,err)}
}
