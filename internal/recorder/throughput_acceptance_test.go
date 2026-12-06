package recorder

import (
 "encoding/binary"
 "fmt"
 "os"
 "path/filepath"
 "testing"
 "time"
 "modbus-ai-studio/internal/modbus"
)

// Opt-in acceptance workload, not a claim of field-device throughput.
// Offer 10,500 valid simulated TCP response frames per second for 10 seconds.
// The acceptance floor remains 10,000 committed/s INCLUDING drain and Close.
// Offering exactly the floor makes the result dominated by shutdown latency.
func TestRecorderThroughputAcceptance(t *testing.T){
 if os.Getenv("MODBUS_RECORDER_BENCH")!="1"{t.Skip("set MODBUS_RECORDER_BENCH=1")}
 r,err:=Open(filepath.Join(t.TempDir(),"packets.sqlite3"));if err!=nil{t.Fatal(err)}
 defer r.Close()
 sid,err:=r.StartSession(modbus.ModeTCP,"benchmark",1);if err!=nil{t.Fatal(err)}
 const targetRate=10000
 const offerRate=10500
 seconds:=10
 if os.Getenv("MODBUS_RECORDER_LONG")=="1"{seconds=120}
 total:=offerRate*seconds
 start:=time.Now()
 for i:=0;i<total;i++{
  if i%100==0{time.Sleep(time.Until(start.Add(time.Duration(i)*time.Second/offerRate)))}
  raw:=make([]byte,4);binary.BigEndian.PutUint32(raw,uint32(i))
  frame:=modbus.EncodeADU(modbus.ModeTCP,1,uint16(i),append([]byte{3,4},raw...))
  err:=r.Record(sid,modbus.Packet{Time:time.Now(),RequestID:uint64(i+1),Mode:modbus.ModeTCP,Dir:modbus.DirRX,Slave:1,TxID:uint16(i),Function:3,Count:2,Raw:frame,Status:modbus.StatusSuccess,RTT:time.Millisecond})
  if err!=nil&&err!=ErrQueueFull{t.Fatal(err)}
 }
 offeredDuration:=time.Since(start)
 if err:=r.Close();err!=nil{t.Fatal(err)}
 elapsed:=time.Since(start)
 accepted,committed,rejected:=r.Accepted.Load(),r.Committed.Load(),r.RejectedFull.Load()
 files,err:=r.Files();if err!=nil{t.Fatal(err)}
 var bytes,walBytes,rows,projected int64
 for _,path:=range files{
  info,err:=os.Stat(path);if err!=nil{t.Fatal(err)};bytes+=info.Size()
  if info,err:=os.Stat(path+"-wal");err==nil{walBytes+=info.Size()}
  db,err:=readDatabase(path);if err!=nil{t.Fatal(err)}
  var count,live int64
  err=db.QueryRow("SELECT count(*) FROM packets").Scan(&count)
  if err==nil{err=db.QueryRow("SELECT count(*) FROM live_events").Scan(&live)}
  db.Close();if err!=nil{t.Fatal(err)};rows+=count;projected+=live
 }
 fmt.Printf("SQLITE_TIMING batches=%d write_ms=%.3f max_batch_ms=%.3f rotations=%d rotation_ms=%.3f max_rotation_ms=%.3f\n",r.writeBatches.Load(),float64(r.writeNS.Load())/1e6,float64(r.maxWriteNS.Load())/1e6,r.rotationCount.Load(),float64(r.rotationNS.Load())/1e6,float64(r.maxRotationNS.Load())/1e6)
 fmt.Printf("ROTATION_TIMING prepare_ms=%.3f publish_ms=%.3f wait_previous_ms=%.3f cleanup_ms=%.3f max_cleanup_ms=%.3f\n",float64(r.rotationPrepareNS.Load())/1e6,float64(r.rotationPublishNS.Load())/1e6,float64(r.rotationWaitNS.Load())/1e6,float64(r.rotationOldCleanupNS.Load())/1e6,float64(r.maxRotationOldCleanupNS.Load())/1e6)
 fmt.Printf("RECORDER_BENCH target_rate=10000 offered_rate=10500 offered=%d accepted=%d committed=%d rejected=%d unknown=%d uncommitted=%d offer_seconds=%.3f total_seconds=%.3f committed_per_sec=%.1f rows=%d projected=%d volumes=%d db_bytes=%d wal_bytes_after_close=%d frame_bytes=13\n",total,accepted,committed,rejected,r.OutcomeUnknown.Load(),r.Uncommitted.Load(),offeredDuration.Seconds(),elapsed.Seconds(),float64(committed)/elapsed.Seconds(),rows,projected,len(files),bytes,walBytes)
 if accepted+rejected!=int64(total)||committed!=accepted||rows!=committed||projected!=committed||r.OutcomeUnknown.Load()!=0||r.Uncommitted.Load()!=0{t.Fatal("record accounting mismatch")}
 if rejected!=0||float64(committed)/elapsed.Seconds()<targetRate{t.Fatal("10k/s acceptance target not achieved")}
}
