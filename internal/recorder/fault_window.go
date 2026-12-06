package recorder

import (
 "context"
 "database/sql"
 "errors"
 "fmt"
 "os"
 "time"
)

const faultWindowSchema=`
CREATE TABLE IF NOT EXISTS frozen_fault_windows(
 window_uid TEXT PRIMARY KEY, session_id INTEGER NOT NULL,
 anchor_ns INTEGER NOT NULL, from_ns INTEGER NOT NULL,to_ns INTEGER NOT NULL,
 frozen_at_ms INTEGER NOT NULL, evidence_count INTEGER NOT NULL,
 coverage TEXT NOT NULL CHECK(coverage='UNPROVEN'),
 CHECK(from_ns<=anchor_ns AND anchor_ns<=to_ns)
) STRICT;
CREATE TABLE IF NOT EXISTS frozen_fault_refs(
 window_uid TEXT NOT NULL REFERENCES frozen_fault_windows(window_uid),
 kind TEXT NOT NULL CHECK(kind IN ('EVR1','PCAPNG')),
 capture_uid TEXT NOT NULL, name TEXT NOT NULL, payload_sha256 TEXT NOT NULL,
 PRIMARY KEY(window_uid,kind,capture_uid)
) STRICT;
CREATE INDEX IF NOT EXISTS frozen_fault_segment_refs ON frozen_fault_refs(name);
CREATE TABLE IF NOT EXISTS frozen_fault_segments(
 window_uid TEXT NOT NULL REFERENCES frozen_fault_windows(window_uid),kind TEXT NOT NULL CHECK(kind IN ('EVR1','PCAPNG')),
 name TEXT NOT NULL,segment_sha256 TEXT NOT NULL,matching_count INTEGER NOT NULL CHECK(matching_count>0),
 PRIMARY KEY(window_uid,kind,name)
) STRICT;
CREATE INDEX IF NOT EXISTS frozen_fault_segments_name ON frozen_fault_segments(name);
`
type FrozenFaultWindow struct{
 UID string `json:"window_uid"`
 SessionID int64 `json:"session_id,string"`
 AnchorNS int64 `json:"anchor_ns,string"`
 FromNS int64 `json:"from_ns,string"`
 ToNS int64 `json:"to_ns,string"`
 EvidenceCount int64 `json:"evidence_count"`
 Coverage string `json:"coverage"`
}

// FreezeFaultWindow pins already committed evidence in a completed window.
// Stop recorders and flush pending observations before calling. This is not
// proof of complete capture: process-level gap counts cannot establish an
// exact session's missing observations. No segment cleanup is enabled.
func FreezeFaultWindow(ctx context.Context,root string,session int64,anchor time.Time)(FrozenFaultWindow,error){
 var out FrozenFaultWindow
 if session<=0||anchor.IsZero(){return out,errors.New("session and fault time required")}
 from,to:=anchor.Add(-30*time.Second),anchor.Add(10*time.Second)
 if from.Before(time.Unix(0,0))||to.After(time.Now())||to.UnixNano()<=anchor.UnixNano(){return out,errors.New("fault window must have ended and have valid timestamps")}
 if _,err:=os.Stat(root+".evidence/index.sqlite");err!=nil{return out,err}
 s,err:=openEVRStore(root);if err!=nil{return out,err};defer s.db.Close()
 if _,err:=s.recover(ctx);err!=nil{return out,err}
 out=FrozenFaultWindow{newEvidenceUID().String(),session,anchor.UnixNano(),from.UnixNano(),to.UnixNano(),0,"UNPROVEN"}
 err=s.locked(ctx,func(c *sql.Conn)error{
  if err:=requireEvidenceOpen(ctx,c);err!=nil{return err}
  return pinFaultWindow(ctx,c,&out,false)
 })
 if err!=nil{return FrozenFaultWindow{},fmt.Errorf("freeze fault window: %w",err)}
 return out,nil
}

// FrozenSegmentReferences is a read-only guard for future retention logic.
// A nonzero result means the segment must not be reclaimed, even if another
// overlapping window is no longer active.
func FrozenSegmentReferences(ctx context.Context,root,name string)(int64,error){
 if !bundleNameValid("evidence/"+name){return 0,errors.New("invalid segment name")}
 db,err:=readDatabase(root+".evidence/index.sqlite");if err!=nil{return 0,err};defer db.Close()
 var n int64
 err=db.QueryRowContext(ctx,"SELECT count(*) FROM (SELECT window_uid FROM frozen_fault_refs WHERE name=? UNION SELECT window_uid FROM frozen_fault_segments WHERE name=?)",name,name).Scan(&n)
 return n,err
}

func pinFaultWindow(ctx context.Context,c *sql.Conn,w *FrozenFaultWindow,allowEmpty bool)error{
  if _,err:=c.ExecContext(ctx,"INSERT INTO frozen_fault_windows VALUES(?,?,?,?,?,?,0,'UNPROVEN')",w.UID,w.SessionID,w.AnchorNS,w.FromNS,w.ToNS,time.Now().UnixMilli());err!=nil{return err}
  // Bound the number of persisted references and reject rather than truncate.
  const selectEVR="SELECT ?, 'EVR1', r.capture_uid,f.name,r.sha256 FROM evr_records r JOIN evr_files f ON f.file_uid=r.file_uid WHERE f.status IN ('INDEXED','RECOVERED') AND r.session_id=? AND r.captured_at_ns BETWEEN ? AND ?"
  const selectNetwork="SELECT ?, 'PCAPNG', r.capture_uid,r.name,r.sha256 FROM network_packets r JOIN network_files f ON f.name=r.name WHERE f.status='INDEXED' AND r.session_id=? AND r.timestamp_ns BETWEEN ? AND ?"
  for _,q:=range []string{selectEVR,selectNetwork}{
   res,err:=c.ExecContext(ctx,"INSERT INTO frozen_fault_refs "+q+" LIMIT 100001",w.UID,w.SessionID,w.FromNS,w.ToNS)
   if err!=nil{return err}
   n,err:=res.RowsAffected();if err!=nil{return err}
   w.EvidenceCount+=n
   if w.EvidenceCount>100000{return errors.New("fault window evidence limit exceeded")}
  }
  if !allowEmpty&&w.EvidenceCount==0{return errors.New("no verified associated evidence in fault window")}
  _,err:=c.ExecContext(ctx,"UPDATE frozen_fault_windows SET evidence_count=? WHERE window_uid=?",w.EvidenceCount,w.UID)
  return err
}
