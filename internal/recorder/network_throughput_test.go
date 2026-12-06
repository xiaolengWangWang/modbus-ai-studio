package recorder

import (
 "context"
 "encoding/binary"
 "fmt"
 "os"
 "path/filepath"
 "testing"
 "time"

 "modbus-ai-studio/internal/modbus"
 "modbus-ai-studio/internal/transport"
)

// Synthetic Ethernet observations test the storage path, not the NIC or
// operating-system capture backend. Do not describe these as actual traffic.
func TestNetworkThroughputAcceptance(t *testing.T){
 if os.Getenv("MODBUS_NETWORK_BENCH")!="1"{t.Skip("set MODBUS_NETWORK_BENCH=1")}
 t.Setenv("MODBUS_LIVE_EVR","1")
 root:=filepath.Join(t.TempDir(),"packets.sqlite3")
 r,err:=Open(root);if err!=nil{t.Fatal(err)};defer r.Close()
 sid,err:=r.StartSession(modbus.ModeTCP,"synthetic-network",1);if err!=nil{t.Fatal(err)}
 const rate=10500
 const total=rate*10
 start:=time.Now()
 peak:=0
 for i:=0;i<total;i++{
  if i%100==0{time.Sleep(time.Until(start.Add(time.Duration(i)*time.Second/rate)))}
  raw:=make([]byte,64);binary.BigEndian.PutUint32(raw[60:],uint32(i))
  err:=r.Capture(sid,"synthetic",transport.CaptureRecord{Layer:"NETWORK",Time:time.Now(),LinkType:1,OriginalLength:64,Raw:raw})
  if err!=nil&&err!=ErrQueueFull{t.Fatal(err)}
  peak=max(peak,len(r.ch))
 }
 if err:=r.Close();err!=nil{t.Fatal(err)}
 elapsed:=time.Since(start)
 s,err:=openEVRStore(root);if err!=nil{t.Fatal(err)};defer s.db.Close()
 var indexed,segments,issues int64
 if err:=s.db.QueryRow("SELECT count(*) FROM network_packets").Scan(&indexed);err!=nil{t.Fatal(err)}
 if err:=s.db.QueryRow("SELECT count(*) FROM network_files WHERE status='INDEXED'").Scan(&segments);err!=nil{t.Fatal(err)}
 if _,err:=s.recover(context.Background());err!=nil{t.Fatal(err)}
 if err:=s.db.QueryRow("SELECT count(*) FROM evr_integrity_issues").Scan(&issues);err!=nil{t.Fatal(err)}
 files,err:=r.Files();if err!=nil{t.Fatal(err)}
 var legacy int64
 for _,path:=range files{
  if err:=r.WalkCapturesFile(path,sid,func(_ string,p transport.CaptureRecord)error{
   if p.Layer!="NETWORK"||len(p.Raw)!=64||p.OriginalLength!=64{return fmt.Errorf("invalid legacy capture")}
   legacy++;return nil
  });err!=nil{t.Fatal(err)}
 }
 fmt.Printf("NETWORK_TIMING write_sync_ms=%.3f scan_ms=%.3f index_ms=%.3f commit_ms=%.3f max_commit_ms=%.3f commits=%d pipeline_groups=%d\n",float64(r.evidence.writeNS.Load())/1e6,float64(r.evidence.scanNS.Load())/1e6,float64(r.evidence.indexNS.Load())/1e6,float64(r.evidence.commitNS.Load())/1e6,float64(r.evidence.maxCommitNS.Load())/1e6,r.evidence.commitCount.Load(),r.pipelineGroups.Load())
 actual:=float64(indexed)/elapsed.Seconds()
 fmt.Printf("NETWORK_BENCH offered=%d accepted=%d committed=%d rejected=%d indexed=%d legacy=%d segments=%d integrity_issues=%d peak_queue=%d elapsed=%.3f indexed_per_sec=%.1f frame_bytes=64\n",total,r.Accepted.Load(),r.Committed.Load(),r.RejectedFull.Load(),indexed,legacy,segments,issues,peak,elapsed.Seconds(),actual)
 if indexed!=total||legacy!=indexed||r.Committed.Load()!=indexed||r.Accepted.Load()!=indexed||r.RejectedFull.Load()!=0||r.OutcomeUnknown.Load()!=0||r.Uncommitted.Load()!=0||issues!=0||actual<10000{t.Fatal("NETWORK 10k/s acceptance target not achieved")}
}
