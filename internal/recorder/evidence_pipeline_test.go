package recorder

import (
 "path/filepath"
 "testing"
 "time"

 "modbus-ai-studio/internal/modbus"
)
func TestEVRPipelineCloseDrainsAndCounts(t *testing.T){
 t.Setenv("MODBUS_LIVE_EVR","1");t.Setenv("MODBUS_EVR_PIPELINE","1")
 root:=filepath.Join(t.TempDir(),"packets.sqlite3")
 r,err:=Open(root);if err!=nil{t.Fatal(err)}
 sid,err:=r.StartSession(modbus.ModeTCP,"sim",1);if err!=nil{t.Fatal(err)}
 const count=2*evrGroupLimit+100
 for i:=0;i<count;i++{
  if err:=r.Record(sid,modbus.Packet{Time:time.Now(),Mode:modbus.ModeTCP,Dir:modbus.DirRX,Status:modbus.StatusSuccess,Raw:[]byte{1,2,3}});err!=nil{t.Fatal(err)}
 }
 if err:=r.Close();err!=nil{t.Fatal(err)}
 if r.Accepted.Load()!=count||r.Committed.Load()!=count||r.pipelineGroups.Load()<3||r.Uncommitted.Load()!=0||r.OutcomeUnknown.Load()!=0{t.Fatal("pipeline accounting mismatch")}
 s,err:=openEVRStore(root);if err!=nil{t.Fatal(err)};defer s.db.Close()
 var n int
 if err:=s.db.QueryRow("SELECT count(*) FROM evr_records").Scan(&n);err!=nil||n!=count{t.Fatalf("external index %d %v",n,err)}
}
func TestEVRPipelineFailureAccountsAllAccepted(t *testing.T){
 t.Setenv("MODBUS_LIVE_EVR","1");t.Setenv("MODBUS_EVR_PIPELINE","1")
 root:=filepath.Join(t.TempDir(),"packets.sqlite3")
 r,err:=Open(root);if err!=nil{t.Fatal(err)}
 for range 100{
  if err:=r.Record(-1,modbus.Packet{Time:time.Now(),Mode:modbus.ModeTCP,Dir:modbus.DirRX,Status:modbus.StatusSuccess,Raw:[]byte{1}});err!=nil{break}
 }
 if err:=r.Close();err==nil{t.Fatal("invalid session committed")}
 if r.Accepted.Load()!=r.Committed.Load()+r.Uncommitted.Load()+r.OutcomeUnknown.Load()||r.Uncommitted.Load()==0{t.Fatal("failed pipeline accounting mismatch")}
}

func TestSynchronousBatchPreflightPreservesBounds(t *testing.T) {
 if synchronousBatchLimit(true,false)!=evrGroupLimit||synchronousBatchLimit(true,true)!=500||synchronousBatchLimit(false,false)!=500{t.Fatal("unexpected synchronous group limits")}
 for _,tc:=range []struct{count,bytes,next,limit int;want bool}{
  {499,1000,100,500,false},
  {500,1000,100,500,true},
  {evrGroupLimit-1,1000,100,500,true},
  {evrGroupLimit-1,1000,100,evrGroupLimit,false},
  {1,maxBatchBytes-1,2,500,true},
  {1,maxBatchBytes-1,1,500,false},
  {0,0,maxBatchBytes+1,500,false},
 }{
  if got:=synchronousBatchNeedsFlush(tc.count,tc.bytes,tc.next,tc.limit);got!=tc.want{t.Fatalf("preflight %+v: %v",tc,got)}
 }
}

func TestEvidenceCollectorStagesWhileWriterBusy(t *testing.T){
 r:=&Recorder{ch:make(chan item,recorderQueueLimit),captureSlots:make(chan struct{},recorderCaptureQueueLimit)}
 const total=2*evrGroupLimit+100
 for i:=0;i<total;i++{r.ch<-item{session:int64(i+1)}}
 close(r.ch)
 ready:=make(chan []item,1)
 go r.collectEvidenceGroups(ready)
 first:=<-ready
 if len(first)!=evrGroupLimit{t.Fatalf("first group size %d",len(first))}
 // Simulate the writer holding its first group during a disk stall.
 // One complete next group can wait; the collector still owns a bounded
 // remainder. Ingress therefore drains without a compatibility commit.
 deadline:=time.Now().Add(5*time.Second)
 for len(r.ch)!=0&&time.Now().Before(deadline){time.Sleep(time.Millisecond)}
 if len(r.ch)!=0{t.Fatal("collector stopped draining during writer stall")}
 count:=0
 check:=func(group []item){
  if len(group)>evrGroupLimit{t.Fatalf("oversized group %d",len(group))}
  for _,it:=range group{count++;if it.session!=int64(count){t.Fatalf("order mismatch at %d: %d",count,it.session)}}
 }
 check(first)
 for group:=range ready{check(group)}
 if count!=total{t.Fatalf("staged records %d want %d",count,total)}
}
