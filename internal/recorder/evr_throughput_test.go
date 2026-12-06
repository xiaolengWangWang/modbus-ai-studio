package recorder

import (
 "fmt"
 "os"
 "path/filepath"
 "testing"
 "time"

 "modbus-ai-studio/internal/modbus"
)
func TestEVRThroughputAcceptance(t *testing.T){
 if os.Getenv("MODBUS_EVR_BENCH")!="1"{t.Skip("set MODBUS_EVR_BENCH=1")}
 t.Setenv("MODBUS_LIVE_EVR","1")
 root:=filepath.Join(t.TempDir(),"packets.sqlite3")
 r,err:=Open(root);if err!=nil{t.Fatal(err)};defer r.Close()
 sid,err:=r.StartSession(modbus.ModeTCP,"benchmark",1);if err!=nil{t.Fatal(err)}
 const rate=10500
 seconds:=10
 if os.Getenv("MODBUS_EVR_LONG")=="1"{seconds=120}
 total:=rate*seconds
 start:=time.Now()
 peak:=0
 var maxOfferLag time.Duration
 for i:=0;i<total;i++{
  if i%100==0{due:=start.Add(time.Duration(i)*time.Second/rate);time.Sleep(time.Until(due));maxOfferLag=max(maxOfferLag,time.Since(due))}
  raw:=modbus.EncodeADU(modbus.ModeTCP,1,uint16(i),[]byte{3,4,0,0,byte(i>>8),byte(i)})
  err:=r.Record(sid,modbus.Packet{Time:time.Now(),Mode:modbus.ModeTCP,Dir:modbus.DirRX,Status:modbus.StatusSuccess,RequestID:uint64(i+1),Function:3,Slave:1,TxID:uint16(i),Raw:raw})
  if err!=nil&&err!=ErrQueueFull{t.Fatal(err)}
  peak=max(peak,len(r.ch))
 }
 offeredDuration:=time.Since(start)
 if err:=r.Close();err!=nil{t.Fatal(err)}
 elapsed:=time.Since(start)
 s,err:=openEVRStore(root);if err!=nil{t.Fatal(err)};defer s.db.Close()
 var rows,segments int64
 if err:=s.db.QueryRow("SELECT count(*) FROM evr_records").Scan(&rows);err!=nil{t.Fatal(err)}
 if err:=s.db.QueryRow("SELECT count(*) FROM evr_files WHERE status='INDEXED'").Scan(&segments);err!=nil{t.Fatal(err)}
 fmt.Printf("EVR_TIMING write_sync_ms=%.3f scan_ms=%.3f index_ms=%.3f transaction_ms=%.3f\n",float64(r.evidence.writeNS.Load())/1e6,float64(r.evidence.scanNS.Load())/1e6,float64(r.evidence.indexNS.Load())/1e6,float64(r.evidence.transactionNS.Load())/1e6)
 fmt.Printf("EVR_SQL_TIMING begin_ms=%.3f commit_ms=%.3f max_commit_ms=%.3f slow_commits_50ms=%d commits=%d\n",float64(r.evidence.beginNS.Load())/1e6,float64(r.evidence.commitNS.Load())/1e6,float64(r.evidence.maxCommitNS.Load())/1e6,r.evidence.slowCommits.Load(),r.evidence.commitCount.Load())
 fmt.Printf("EVR_CHECKPOINT count=%d total_ms=%.3f max_ms=%.3f incomplete=%d frames=%d backlog=%d deferred=%d\n",r.evidence.checkpointCount.Load(),float64(r.evidence.checkpointNS.Load())/1e6,float64(r.evidence.maxCheckpointNS.Load())/1e6,r.evidence.checkpointBusy.Load(),r.evidence.checkpointFrames.Load(),r.evidence.checkpointBacklog.Load(),r.evidence.checkpointDeferred.Load())
 fmt.Printf("EVR_STALLS writer_cache_kib=%d slow_commit_bg_checkpoint_overlap=%d slow_commit_no_bg_overlap=%d sampled_wal_max_bytes=%d\n",evrWriterCacheKiB,r.evidence.slowCommitCheckpointOverlap.Load(),r.evidence.slowCommitNoOverlap.Load(),r.evidence.maxObservedWALBytes.Load())
 fmt.Printf("EVR_PIPELINE groups=%d wait_ms=%.3f\n",r.pipelineGroups.Load(),float64(r.pipelineWaitNS.Load())/1e6)
 fmt.Printf("EVR_OFFER peak_queue=%d max_offer_lag_ms=%.3f offer_seconds=%.3f drain_seconds=%.3f\n",peak,float64(maxOfferLag.Nanoseconds())/1e6,offeredDuration.Seconds(),(elapsed-offeredDuration).Seconds())
 committed:=r.Committed.Load();rejected:=r.RejectedFull.Load()
 actual:=float64(rows)/elapsed.Seconds()
 fmt.Printf("EVR_BENCH offered=%d accepted=%d committed=%d rejected=%d indexed=%d segments=%d elapsed=%.3f indexed_per_sec=%.1f\n",total,r.Accepted.Load(),committed,rejected,rows,segments,elapsed.Seconds(),actual)
 if rows!=committed||rows!=int64(total)||rejected!=0||r.OutcomeUnknown.Load()!=0||r.Uncommitted.Load()!=0||actual<10000{t.Fatal("EVR 10k/s acceptance target not achieved")}
}
