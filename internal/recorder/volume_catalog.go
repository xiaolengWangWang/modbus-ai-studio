package recorder

import (
 "cmp"
 "context"
 "strings"
 "database/sql"
 "slices"
 "errors"
 "fmt"
 "os"
 "path/filepath"
 "time"
)

const catalogSchema = `
CREATE TABLE IF NOT EXISTS volumes (
 name TEXT PRIMARY KEY,
 state TEXT NOT NULL CHECK(state IN ('CANDIDATE','PUBLISHED')),
 checkpoint_pending INTEGER NOT NULL DEFAULT 0 CHECK(checkpoint_pending IN (0,1)),
 updated_at INTEGER NOT NULL
) STRICT;
CREATE TABLE IF NOT EXISTS snapshot_archives (
 archive_uid TEXT PRIMARY KEY,
 source_name TEXT NOT NULL,
 source_generation INTEGER NOT NULL,
 relative_path TEXT NOT NULL UNIQUE,
 archive_sha256 TEXT NOT NULL CHECK(length(archive_sha256)=64),
 database_sha256 TEXT NOT NULL CHECK(length(database_sha256)=64),
 verified_at INTEGER NOT NULL,
 UNIQUE(source_name,source_generation)
) STRICT;
CREATE TABLE IF NOT EXISTS sealed_evidence_archives (
 archive_uid TEXT PRIMARY KEY,source_name TEXT NOT NULL,sealed_at_ms INTEGER NOT NULL,
 segment_count INTEGER NOT NULL CHECK(segment_count>=0),relative_path TEXT NOT NULL UNIQUE,
 archive_sha256 TEXT NOT NULL CHECK(length(archive_sha256)=64),
 manifest_sha256 TEXT NOT NULL CHECK(length(manifest_sha256)=64),
 archive_size_bytes INTEGER NOT NULL CHECK(archive_size_bytes>0),
 verified_at_ms INTEGER NOT NULL,
 status TEXT NOT NULL CHECK(status='VERIFIED')
) STRICT;
CREATE TABLE IF NOT EXISTS sealed_evidence_archive_items (
 archive_uid TEXT NOT NULL REFERENCES sealed_evidence_archives(archive_uid),
 relative_path TEXT NOT NULL,size_bytes INTEGER NOT NULL CHECK(size_bytes>0),
 sha256 TEXT NOT NULL CHECK(length(sha256)=64),
 PRIMARY KEY(archive_uid,relative_path)
) STRICT;
CREATE TABLE IF NOT EXISTS sealed_archive_holds (
 hold_uid TEXT PRIMARY KEY,
 archive_uid TEXT NOT NULL REFERENCES sealed_evidence_archives(archive_uid) ON DELETE RESTRICT,
 kind TEXT NOT NULL CHECK(kind IN ('READER','DIAGNOSTIC','MANUAL')),
 created_at_ms INTEGER NOT NULL
) STRICT;
CREATE INDEX IF NOT EXISTS sealed_archive_holds_archive ON sealed_archive_holds(archive_uid);
` + captureGapLedgerDDL

const captureGapLedgerDDL = `CREATE TABLE IF NOT EXISTS capture_gap_ledger (
 gap_uid TEXT PRIMARY KEY,
 observed_at_ms INTEGER NOT NULL,
 reason TEXT NOT NULL CHECK(reason IN ('QUEUE_FULL','WRITE_FAILED','UNCOMMITTED','COMMIT_UNKNOWN','SPACE_BUDGET','SPACE_LOW','SPACE_UNKNOWN')),
 affected_count INTEGER NOT NULL CHECK(affected_count>0),
 session_id INTEGER NOT NULL DEFAULT 0 CHECK(session_id>=0),
 first_observed_ms INTEGER NOT NULL DEFAULT 0 CHECK(first_observed_ms>=0),
 last_observed_ms INTEGER NOT NULL DEFAULT 0 CHECK(last_observed_ms>=first_observed_ms)
) STRICT;`

// The catalog is separate from packet volumes and uses SQLite transactions,
// rather than a non-atomic overwritten JSON file. Published volumes are not
// exclusive active leases: existing multi-process recording remains supported.
func (r *Recorder) catalogPath() string {return r.root+".volumes.sqlite"}
func (r *Recorder) openCatalog()(*sql.DB,error){
 db,err:=sql.Open(driverName,fileURI(r.catalogPath())+"?_pragma=busy_timeout(5000)&_pragma=synchronous(FULL)&_pragma=foreign_keys(1)")
 if err!=nil{return nil,err}
 db.SetMaxOpenConns(1)
 if _,err:=db.Exec(catalogSchema);err!=nil{db.Close();return nil,err}
 if err:=migrateCaptureGapLedger(db);err!=nil{db.Close();return nil,err}
 return db,nil
}
func (r *Recorder) registerCandidate(path string)error{
 db,err:=r.openCatalog();if err!=nil{return err};defer db.Close()
 _,err=db.Exec("INSERT INTO volumes(name,state,updated_at) VALUES(?,'CANDIDATE',?)",filepath.Base(path),time.Now().UnixMilli())
 return err
}
func (r *Recorder) publishVolume(path,old string)error{
 db,err:=r.openCatalog();if err!=nil{return err};defer db.Close()
 tx,err:=db.Begin();if err!=nil{return err};defer tx.Rollback()
 now:=time.Now().UnixMilli()
 if _,err:=tx.Exec("INSERT INTO volumes(name,state,updated_at) VALUES(?,'PUBLISHED',?) ON CONFLICT(name) DO UPDATE SET state='PUBLISHED',updated_at=excluded.updated_at",filepath.Base(path),now);err!=nil{return err}
 if old!=""&&old!=path {
  if _,err:=tx.Exec("INSERT INTO volumes(name,state,checkpoint_pending,updated_at) VALUES(?,'PUBLISHED',1,?) ON CONFLICT(name) DO UPDATE SET checkpoint_pending=1,updated_at=excluded.updated_at",filepath.Base(old),now);err!=nil{return err}
 }
 return tx.Commit()
}

// Files excludes unpublished candidates and empty crash remnants from history
// and startup selection. Allocation still scans all disk names so no source
// file can be overwritten. Unknown nonempty legacy volumes remain readable.
func (r *Recorder) Files()([]string,error){
 files,err:=r.diskFiles();if err!=nil{return nil,err}
 states:=map[string]string{}
 if _,err:=os.Stat(r.catalogPath());err==nil{
  db,err:=r.openCatalog();if err!=nil{return nil,err};defer db.Close()
  rows,err:=db.Query("SELECT name,state FROM volumes");if err!=nil{return nil,err};defer rows.Close()
  for rows.Next(){var name,state string;if err:=rows.Scan(&name,&state);err!=nil{return nil,err};states[name]=state}
  if err:=rows.Err();err!=nil{return nil,err}
 }else if !errors.Is(err,os.ErrNotExist){return nil,err}
 out:=make([]string,0,len(files))
 seen:=map[string]bool{}
 for _,path:=range files{
  name:=filepath.Base(path);seen[name]=true
  if states[name]=="CANDIDATE"{continue}
  info,err:=os.Stat(path);if err!=nil{return nil,err}
  if info.Size()==0 {
   if states[name]=="PUBLISHED"{return nil,fmt.Errorf("published volume is empty: %s",name)}
   continue
  }
  out=append(out,path)
 }
 for name,state:=range states{
  if state!="PUBLISHED"||seen[name]{continue}
  // A concurrent writer may publish after ReadDir but before our catalog
  // snapshot. Recheck the exact path instead of reporting a missing volume.
  if filepath.Base(name)!=name{return nil,fmt.Errorf("invalid catalog volume name: %q",name)}
  path:=filepath.Join(filepath.Dir(r.root),name)
  if _,ok:=r.fileIndex(path);!ok{return nil,fmt.Errorf("invalid catalog volume: %s",name)}
  info,err:=os.Stat(path)
  if err!=nil{return nil,fmt.Errorf("published recorder volume missing: %s: %w",name,err)}
  if info.Size()==0{return nil,fmt.Errorf("published volume is empty: %s",name)}
  out=append(out,path)
 }
 slices.SortFunc(out,func(a,b string)int{x,_:=r.fileIndex(a);y,_:=r.fileIndex(b);return cmp.Compare(x,y)})
 return out,nil
}

// VolumeState is a persistent recovery diagnostic. PUBLISHED does not mean
// sealed or exclusively owned. Pending checkpoints must never authorize deletion.
type VolumeState struct {
 Name string
 State string
 CheckpointPending bool
 UpdatedAt int64
}

// VolumeStates returns persisted catalog entries, including interrupted candidates.
// The caller must inspect a candidate separately before attempting recovery.
func (r *Recorder) VolumeStates()([]VolumeState,error){
 db,err:=r.openCatalog();if err!=nil{return nil,err};defer db.Close()
 rows,err:=db.Query("SELECT name,state,checkpoint_pending,updated_at FROM volumes ORDER BY name");if err!=nil{return nil,err};defer rows.Close()
 var out []VolumeState
 for rows.Next(){var v VolumeState;if err:=rows.Scan(&v.Name,&v.State,&v.CheckpointPending,&v.UpdatedAt);err!=nil{return nil,err};out=append(out,v)}
 return out,rows.Err()
}

// Upgrade the old CHECK constraint without losing previously recorded gaps.
// Recheck after acquiring the write transaction to handle concurrent opens.
func migrateCaptureGapLedger(db *sql.DB)error{
 var ddl string
 if err:=db.QueryRow("SELECT sql FROM sqlite_master WHERE type='table' AND name='capture_gap_ledger'").Scan(&ddl);err!=nil{return err}
 if strings.Contains(ddl,"'SPACE_UNKNOWN'")&&strings.Contains(ddl,"last_observed_ms"){return nil}
 ctx,cancel:=context.WithTimeout(context.Background(),10*time.Second);defer cancel()
 conn,err:=db.Conn(ctx);if err!=nil{return err};defer conn.Close()
 if _,err:=conn.ExecContext(ctx,"BEGIN IMMEDIATE");err!=nil{return err}
 committed:=false
 defer func(){if !committed{conn.ExecContext(context.Background(),"ROLLBACK")}}()
 if err:=conn.QueryRowContext(ctx,"SELECT sql FROM sqlite_master WHERE type='table' AND name='capture_gap_ledger'").Scan(&ddl);err!=nil{return err}
 if !strings.Contains(ddl,"'SPACE_UNKNOWN'"){
  for _,q:=range []string{
   "ALTER TABLE capture_gap_ledger RENAME TO capture_gap_ledger_legacy",
   captureGapLedgerDDL,
   "INSERT INTO capture_gap_ledger(gap_uid,observed_at_ms,reason,affected_count) SELECT gap_uid,observed_at_ms,reason,affected_count FROM capture_gap_ledger_legacy",
   "DROP TABLE capture_gap_ledger_legacy",
  }{if _,err:=conn.ExecContext(ctx,q);err!=nil{return err}}
 }else if !strings.Contains(ddl,"last_observed_ms"){
  for _,q:=range []string{
   "ALTER TABLE capture_gap_ledger ADD COLUMN session_id INTEGER NOT NULL DEFAULT 0 CHECK(session_id>=0)",
   "ALTER TABLE capture_gap_ledger ADD COLUMN first_observed_ms INTEGER NOT NULL DEFAULT 0 CHECK(first_observed_ms>=0)",
   "ALTER TABLE capture_gap_ledger ADD COLUMN last_observed_ms INTEGER NOT NULL DEFAULT 0 CHECK(last_observed_ms>=first_observed_ms)",
  }{if _,err:=conn.ExecContext(ctx,q);err!=nil{return err}}
 }
 if _,err:=conn.ExecContext(ctx,"COMMIT");err!=nil{return err}
 committed=true
 return nil
}
