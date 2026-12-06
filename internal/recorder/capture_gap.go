package recorder

import (
 "crypto/rand"
 "bytes"
 "io"
 "strings"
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
 full,writeFailed,uncommitted,unknown,spaceBudget,spaceLow,spaceUnknown atomic.Int64
 lastError atomic.Pointer[error]
 pending []CaptureGap // recorder loop only, bounded by seven reasons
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
  for _,x:=range []struct{reason string;n *atomic.Int64}{{"QUEUE_FULL",&g.full},{"WRITE_FAILED",&g.writeFailed},{"UNCOMMITTED",&g.uncommitted},{"COMMIT_UNKNOWN",&g.unknown},{"SPACE_BUDGET",&g.spaceBudget},{"SPACE_LOW",&g.spaceLow},{"SPACE_UNKNOWN",&g.spaceUnknown}}{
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
 // If a pending retry succeeded, drain counters accumulated while it failed.
 // During regular operation let the next tick handle new observations.
}
func (r *Recorder) persistCaptureGaps(gaps []CaptureGap)error{
 db,err:=r.openCatalog();if err!=nil{return err};defer db.Close()
 tx,err:=db.Begin();if err!=nil{return err};defer tx.Rollback()
 for _,g:=range gaps{
  if _,err:=insertGap(tx,g);err!=nil{return err}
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
 return errors.Join(f.Sync(),f.Close(),syncEvidenceDir(filepath.Dir(r.root)))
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

func insertGap(tx *sql.Tx,g CaptureGap)(bool,error){
 res,err:=tx.Exec("INSERT INTO capture_gap_ledger(gap_uid,observed_at_ms,reason,affected_count) VALUES(?,?,?,?) ON CONFLICT(gap_uid) DO NOTHING",g.UID,g.ObservedAtMS,g.Reason,g.Count)
 if err!=nil{return false,err}
 n,err:=res.RowsAffected();if err!=nil{return false,err}
 if n==1{return true,nil}
 var stored CaptureGap
 if err:=tx.QueryRow("SELECT gap_uid,observed_at_ms,reason,affected_count FROM capture_gap_ledger WHERE gap_uid=?",g.UID).Scan(&stored.UID,&stored.ObservedAtMS,&stored.Reason,&stored.Count);err!=nil{return false,err}
 if stored!=g{return false,errors.New("capture gap UID conflicts with existing ledger")}
 return false,nil
}
func validGap(g CaptureGap)bool{
 if len(g.UID)<16||len(g.UID)>64||g.Count<=0||g.ObservedAtMS<=0{return false}
 for _,c:=range g.UID{if !((c>='a'&&c<='z')||(c>='A'&&c<='Z')||(c>='0'&&c<='9')){return false}}
 switch g.Reason{case "QUEUE_FULL","WRITE_FAILED","UNCOMMITTED","COMMIT_UNKNOWN","SPACE_BUDGET","SPACE_LOW","SPACE_UNKNOWN":return true}
 return false
}
type GapReplayResult struct{
 Inserted int `json:"inserted"`
 AlreadyPresent int `json:"already_present"`
}
// ReplayCaptureGapFile imports one complete emergency log. No original file is
// changed or removed. Conflicting UID/content rolls back the whole import.
func ReplayCaptureGapFile(root,path string)(GapReplayResult,error){
 var result GapReplayResult
 info,err:=os.Lstat(path);if err!=nil{return result,err}
 if !info.Mode().IsRegular()||info.Size()>65536{return result,errors.New("invalid emergency gap log")}
 if !strings.HasPrefix(filepath.Base(path),filepath.Base(root)+".capture-gaps-")||!strings.HasSuffix(path,".jsonl"){return result,errors.New("unexpected emergency gap filename")}
 f,err:=os.Open(path);if err!=nil{return result,err};defer f.Close()
 data,err:=io.ReadAll(io.LimitReader(f,65537));if err!=nil{return result,err}
 if len(data)==0||len(data)>65536||data[len(data)-1]!='\n'{return result,errors.New("incomplete or oversized emergency gap log")}
 var entries []CaptureGap
 for _,line:=range bytes.Split(data[:len(data)-1],[]byte{'\n'}){
  var g CaptureGap
  dec:=json.NewDecoder(bytes.NewReader(line));dec.DisallowUnknownFields()
  if err:=dec.Decode(&g);err!=nil{return result,err}
  var trailing any
  if err:=dec.Decode(&trailing);err!=io.EOF{return result,errors.New("extra gap JSON content")}
  if !validGap(g){return result,errors.New("invalid gap record")}
  entries=append(entries,g)
  if len(entries)>7{return result,errors.New("too many gap records")}
 }
 r:=&Recorder{root:root}
 db,err:=r.openCatalog();if err!=nil{return result,err};defer db.Close()
 tx,err:=db.Begin();if err!=nil{return result,err};defer tx.Rollback()
 for _,g:=range entries{
  inserted,err:=insertGap(tx,g);if err!=nil{return GapReplayResult{},err}
  if inserted{result.Inserted++}else{result.AlreadyPresent++}
 }
 if err:=tx.Commit();err!=nil{return GapReplayResult{},err}
 return result,nil
}
