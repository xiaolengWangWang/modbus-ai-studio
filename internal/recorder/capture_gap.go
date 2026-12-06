package recorder

import (
 "crypto/rand"
 "database/sql"
 "encoding/json"
 "errors"
 "fmt"
 "os"
 "path/filepath"
 "sync/atomic"
 "time"
)

// Counts are process-wide capture observations, not decoded Modbus packets.
// They deliberately do not claim exact session/time attribution or NIC loss.
type captureGapCounters struct {
 full,writeFailed,uncommitted,unknown atomic.Int64
 lastError atomic.Pointer[error]
 pending []CaptureGap // recorder loop only, bounded by four reasons
}
type CaptureGap struct {
 UID string `json:"gap_uid"`
 ObservedAtMS int64 `json:"observed_at_ms"`
 Reason string `json:"reason"`
 Count int64 `json:"affected_count"`
}
func (r *Recorder) CaptureGapError()error{
 if err:=r.captureGaps.lastError.Load();err!=nil{return *err}
 return nil
}
func (r *Recorder) flushCaptureGaps(){
 g:=&r.captureGaps
 // If both storage targets failed, retry the same IDs before draining more
 // counters. This bounds memory and permits later deduplication.
 if len(g.pending)==0{
  for _,x:=range []struct{reason string;n *atomic.Int64}{{"QUEUE_FULL",&g.full},{"WRITE_FAILED",&g.writeFailed},{"UNCOMMITTED",&g.uncommitted},{"COMMIT_UNKNOWN",&g.unknown}}{
   if n:=x.n.Swap(0);n>0{g.pending=append(g.pending,CaptureGap{rand.Text(),time.Now().UnixMilli(),x.reason,n})}
  }
 }
 if len(g.pending)==0{return}
 err:=r.persistCaptureGaps(g.pending)
 if err!=nil{
  // A failed commit might have succeeded. The same gap UID is used in
  // emergency JSONL, so reconciliation must deduplicate by UID.
  if fallback:=r.emergencyCaptureGaps(g.pending);fallback!=nil{
   problem:=errors.Join(err,fallback);g.lastError.Store(&problem);return
  }
 }
 g.pending=nil;g.lastError.Store(nil)
}
func (r *Recorder) persistCaptureGaps(gaps []CaptureGap)error{
 db,err:=r.openCatalog();if err!=nil{return err};defer db.Close()
 tx,err:=db.Begin();if err!=nil{return err};defer tx.Rollback()
 for _,g:=range gaps{
  if _,err:=tx.Exec("INSERT OR IGNORE INTO capture_gap_ledger(gap_uid,observed_at_ms,reason,affected_count) VALUES(?,?,?,?)",g.UID,g.ObservedAtMS,g.Reason,g.Count);err!=nil{return err}
 }
 return tx.Commit()
}
func (r *Recorder) emergencyCaptureGaps(gaps []CaptureGap)error{
 // Separate files avoid concurrent process append interleaving. Never replace
 // a previous emergency log. Failed partial files are preserved for review.
 f,err:=os.CreateTemp(filepath.Dir(r.root),filepath.Base(r.root)+".capture-gaps-*.jsonl")
 if err!=nil{return err}
 enc:=json.NewEncoder(f)
 for _,g:=range gaps{if err:=enc.Encode(g);err!=nil{return errors.Join(err,f.Close())}}
 return errors.Join(f.Sync(),f.Close())
}
// CaptureGaps returns catalog rows only. Emergency JSONL files require
// independent reconciliation; they are not silently treated as imported.
func (r *Recorder) CaptureGaps()([]CaptureGap,error){
 db,err:=r.openCatalog();if err!=nil{return nil,err};defer db.Close()
 return readCaptureGaps(db)
}
func readCaptureGaps(db *sql.DB)([]CaptureGap,error){
 rows,err:=db.Query("SELECT gap_uid,observed_at_ms,reason,affected_count FROM capture_gap_ledger ORDER BY observed_at_ms,gap_uid");if err!=nil{return nil,err};defer rows.Close()
 var out []CaptureGap
 for rows.Next(){var g CaptureGap;if err:=rows.Scan(&g.UID,&g.ObservedAtMS,&g.Reason,&g.Count);err!=nil{return nil,fmt.Errorf("capture gap: %w",err)};out=append(out,g)}
 return out,rows.Err()
}
