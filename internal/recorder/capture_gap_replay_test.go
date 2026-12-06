package recorder

import (
 "encoding/json"
 "os"
 "path/filepath"
 "testing"
 "time"
 "crypto/rand"
)
func TestGapReplayIdempotentAndConflict(t *testing.T){
 root:=filepath.Join(t.TempDir(),"packets.sqlite3")
 r:=&Recorder{root:root}
 g:=CaptureGap{UID:rand.Text(),ObservedAtMS:time.Now().UnixMilli(),Reason:"QUEUE_FULL",Count:7}
 if err:=r.emergencyCaptureGaps([]CaptureGap{g});err!=nil{t.Fatal(err)}
 files,err:=filepath.Glob(root+".capture-gaps-*.jsonl");if err!=nil||len(files)!=1{t.Fatalf("files %v %v",files,err)}
 a,err:=ReplayCaptureGapFile(root,files[0]);if err!=nil||a.Inserted!=1{t.Fatalf("first %+v %v",a,err)}
 a,err=ReplayCaptureGapFile(root,files[0]);if err!=nil||a.AlreadyPresent!=1{t.Fatalf("repeat %+v %v",a,err)}
 original,err:=os.ReadFile(files[0]);if err!=nil{t.Fatal(err)}
 conflict:=filepath.Join(filepath.Dir(root),filepath.Base(root)+".capture-gaps-conflict.jsonl")
 newGap:=g;newGap.UID=rand.Text()
 data,_:=json.Marshal(newGap);g.Count++;bad,_:=json.Marshal(g)
 data=append(append(append(data,'\n'),bad...),'\n')
 if err:=os.WriteFile(conflict,data,0600);err!=nil{t.Fatal(err)}
 if _,err:=ReplayCaptureGapFile(root,conflict);err==nil{t.Fatal("conflict accepted")}
 gaps,err:=r.CaptureGaps();if err!=nil||len(gaps)!=1||gaps[0].Count!=7{t.Fatalf("ledger %+v %v",gaps,err)}
 got,err:=os.ReadFile(files[0]);if err!=nil||string(got)!=string(original){t.Fatal("original log modified")}
 if err:=os.WriteFile(conflict,data[:len(data)-1],0600);err!=nil{t.Fatal(err)}
 if _,err:=ReplayCaptureGapFile(root,conflict);err==nil{t.Fatal("partial log accepted")}
}
