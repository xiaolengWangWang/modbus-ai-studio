package recorder

import (
 "context"
 "database/sql"
 "errors"
 "fmt"
 "time"
)

const autoFaultSchema=`
CREATE TABLE IF NOT EXISTS pending_fault_windows(
 window_uid TEXT PRIMARY KEY, session_id INTEGER NOT NULL,
 anchor_ns INTEGER NOT NULL,from_ns INTEGER NOT NULL,to_ns INTEGER NOT NULL,
 created_at_ms INTEGER NOT NULL,
 CHECK(from_ns<=anchor_ns AND anchor_ns<=to_ns)
) STRICT;
CREATE INDEX IF NOT EXISTS pending_fault_session ON pending_fault_windows(session_id,to_ns);
`
// AutoFaultError is sticky for the lifetime of this recorder. A successful
// compatibility commit must not be reported as rolled back because pinning failed.
func(r *Recorder)AutoFaultError()error{
 if e:=r.autoFaultErr.Load();e!=nil{return *e};return nil
}
func(r *Recorder)noteAutoFaultError(err error){
 if err!=nil{e:=fmt.Errorf("automatic fault window: %w",err);var wrapped error=e;r.autoFaultErr.CompareAndSwap(nil,&wrapped)}
}
func(r *Recorder)scheduleAutoFault(session int64,at time.Time){
 ctx,cancel:=context.WithTimeout(context.Background(),5*time.Second);defer cancel()
 r.noteAutoFaultError(r.evidence.scheduleFault(ctx,session,at))
}
func(r *Recorder)queuePacketFaults(batch []item){
 first:=map[int64]time.Time{}
 for _,it:=range batch{
  if it.capture!=nil||it.controlResult!=nil||!abnormal(it.p.Status){continue}
  if at,ok:=first[it.session];!ok||it.p.Time.Before(at){first[it.session]=it.p.Time}
 }
 for id,at:=range first{r.scheduleAutoFault(id,at)}
}
func(s *evrStore)scheduleFault(ctx context.Context,session int64,at time.Time)error{
 if session<=0||at.IsZero(){return errors.New("invalid automatic fault anchor")}
 anchor,from,to:=at.UnixNano(),at.Add(-30*time.Second).UnixNano(),at.Add(10*time.Second).UnixNano()
 if from<0||anchor<from||to<=anchor{return errors.New("invalid automatic fault timestamps")}
 return s.locked(ctx,func(c *sql.Conn)error{
  if err:=requireEvidenceOpen(ctx,c);err!=nil{return err}
  // Coalesce faults in an already pending window's post-trigger interval.
  // Later errors outside that interval form a separate window.
  _,err:=c.ExecContext(ctx,`INSERT INTO pending_fault_windows
 SELECT ?,?,?,?,?,? WHERE NOT EXISTS
 (SELECT 1 FROM pending_fault_windows WHERE session_id=? AND anchor_ns<=? AND to_ns>=?)
 AND NOT EXISTS (SELECT 1 FROM frozen_fault_windows WHERE session_id=? AND anchor_ns<=? AND to_ns>=?)`,
 newEvidenceUID().String(),session,anchor,from,to,time.Now().UnixMilli(),session,anchor,anchor,session,anchor,anchor)
  return err
 })
}
func(r *Recorder)finishAutoFaults(){
 ctx,cancel:=context.WithTimeout(context.Background(),5*time.Second);defer cancel()
 r.noteAutoFaultError(r.evidence.finalizeFaults(ctx,time.Now()))
}
func(s *evrStore)finalizeFaults(ctx context.Context,now time.Time)error{
 // Cheap read for the normal no-error path. The locked query rechecks due rows.
 var due int
 cutoff:=now.Add(-150*time.Millisecond).UnixNano()
 if err:=s.db.QueryRowContext(ctx,"SELECT count(*) FROM pending_fault_windows WHERE to_ns<=?",cutoff).Scan(&due);err!=nil{return err}
 if due==0{return nil}
 return s.locked(ctx,func(c *sql.Conn)error{
  rows,err:=c.QueryContext(ctx,"SELECT window_uid,session_id,anchor_ns,from_ns,to_ns FROM pending_fault_windows WHERE to_ns<=? ORDER BY to_ns,window_uid LIMIT 8",cutoff)
  if err!=nil{return err}
  var pending []FrozenFaultWindow
  for rows.Next(){
   w:=FrozenFaultWindow{Coverage:"UNPROVEN"}
   if err:=rows.Scan(&w.UID,&w.SessionID,&w.AnchorNS,&w.FromNS,&w.ToNS);err!=nil{rows.Close();return err}
   pending=append(pending,w)
  }
  err=rows.Err();rows.Close();if err!=nil{return err}
  for _,w:=range pending{
   // An empty window is still a recorded fault, not a claim of complete
   // evidence. A failed transaction retains the original pending UID.
   if err:=pinAutoSegments(ctx,c,&w);err!=nil{return err}
   if _,err:=c.ExecContext(ctx,"DELETE FROM pending_fault_windows WHERE window_uid=?",w.UID);err!=nil{return err}
  }
  return nil
 })
}

 // Protect full immutable segments instead of generating hundreds of
 // thousands of per-packet references for a 40-second high-rate window.
 // The session and time bounds identify matching records within the segment.
func pinAutoSegments(ctx context.Context,c *sql.Conn,w *FrozenFaultWindow)error{
 if err:=requireEvidenceOpen(ctx,c);err!=nil{return err}
 if _,err:=c.ExecContext(ctx,"INSERT INTO frozen_fault_windows VALUES(?,?,?,?,?,?,0,'UNPROVEN')",w.UID,w.SessionID,w.AnchorNS,w.FromNS,w.ToNS,time.Now().UnixMilli());err!=nil{return err}
 const evr="SELECT ?, 'EVR1', f.name,f.sha256,count(*) FROM evr_records r JOIN evr_files f ON f.file_uid=r.file_uid WHERE f.status IN ('INDEXED','RECOVERED') AND r.session_id=? AND r.captured_at_ns BETWEEN ? AND ? GROUP BY f.name,f.sha256"
 const net="SELECT ?, 'PCAPNG', f.name,f.sha256,count(*) FROM network_packets r JOIN network_files f ON f.name=r.name WHERE f.status='INDEXED' AND r.session_id=? AND r.timestamp_ns BETWEEN ? AND ? GROUP BY f.name,f.sha256"
 for _,q:=range []string{evr,net}{
  if _,err:=c.ExecContext(ctx,"INSERT INTO frozen_fault_segments "+q,w.UID,w.SessionID,w.FromNS,w.ToNS);err!=nil{return err}
 }
 if err:=c.QueryRowContext(ctx,"SELECT coalesce(sum(matching_count),0) FROM frozen_fault_segments WHERE window_uid=?",w.UID).Scan(&w.EvidenceCount);err!=nil{return err}
 _,err:=c.ExecContext(ctx,"UPDATE frozen_fault_windows SET evidence_count=? WHERE window_uid=?",w.EvidenceCount,w.UID)
 return err
}
