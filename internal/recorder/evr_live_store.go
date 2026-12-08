package recorder

import (
 "bufio"
 "context"
 "database/sql"
 "encoding/json"
 "errors"
 "fmt"
 "os"
 "path/filepath"
 "runtime"
 "strings"
 "sync/atomic"
 "time"
)

// A larger writer page cache reduces random-index page churn on growing
// evidence indexes. Keep SQLite cache spilling enabled and FULL durability.
const evrWriterCacheKiB = 32768

// The independent PASSIVE worker remains the normal checkpoint path. Keep
// a finite writer-side fallback, but reduce synchronous checkpoint work on
// COMMIT when a sustained burst causes the worker to defer. This threshold
// counts pages, not bytes, and is not a hard WAL space limit.
const evrAutoCheckpointPages = 32768
const evrIndexSchema = `
CREATE TABLE IF NOT EXISTS evr_files(
 file_uid TEXT PRIMARY KEY, volume_uid TEXT NOT NULL, name TEXT NOT NULL UNIQUE,
 size_bytes INTEGER NOT NULL, durable_size_bytes INTEGER NOT NULL, indexed_size_bytes INTEGER NOT NULL,
 record_count INTEGER NOT NULL, sha256 TEXT NOT NULL,
 status TEXT NOT NULL CHECK(status IN ('INDEXED','RECOVERED','RECOVERED_PARTIAL','QUARANTINED')),
 CHECK(indexed_size_bytes>=72 AND indexed_size_bytes<=durable_size_bytes AND durable_size_bytes<=size_bytes)
) STRICT;
CREATE TABLE IF NOT EXISTS evr_batches(
 batch_uid TEXT PRIMARY KEY, file_uid TEXT NOT NULL REFERENCES evr_files(file_uid),
 expected_count INTEGER NOT NULL, indexed_count INTEGER NOT NULL, batch_sha256 TEXT NOT NULL,
 start_offset INTEGER NOT NULL,end_offset INTEGER NOT NULL,
 indexed_at_ms INTEGER NOT NULL,
 UNIQUE(batch_uid,file_uid),
 CHECK(indexed_count>0 AND indexed_count<=expected_count)
) STRICT;
CREATE TABLE IF NOT EXISTS evr_records(
 capture_uid TEXT PRIMARY KEY,file_uid TEXT NOT NULL, batch_uid TEXT NOT NULL,
 record_seq INTEGER NOT NULL, record_offset INTEGER NOT NULL, file_offset INTEGER NOT NULL,
 record_len INTEGER NOT NULL,raw_len INTEGER NOT NULL,captured_at_ns INTEGER NOT NULL,
 direction INTEGER NOT NULL CHECK(direction BETWEEN 1 AND 3),payload_crc32c INTEGER NOT NULL,
 sha256 TEXT NOT NULL, session_id INTEGER, connection_id TEXT,
 record_json TEXT NOT NULL,
 FOREIGN KEY(batch_uid,file_uid) REFERENCES evr_batches(batch_uid,file_uid),
 UNIQUE(file_uid,record_seq), CHECK(file_offset=record_offset+88),CHECK(record_len=raw_len+100)
) STRICT;
CREATE TABLE IF NOT EXISTS evr_integrity_issues(
 id INTEGER PRIMARY KEY,name TEXT NOT NULL, reason TEXT NOT NULL, missing_records INTEGER NOT NULL DEFAULT 0,
 observed_at_ms INTEGER NOT NULL
) STRICT;
`
type evrStore struct{db *sql.DB;dir string;volume EvidenceUID; writeNS,scanNS,indexNS,transactionNS,beginNS,commitNS,maxCommitNS,slowCommits,commitCount atomic.Int64; checkpointActive atomic.Bool; checkpointStarted atomic.Int64; slowCommitCheckpointOverlap,slowCommitNoOverlap,maxObservedWALBytes atomic.Int64; checkpointCount,checkpointNS,maxCheckpointNS,checkpointBusy,checkpointFrames,checkpointBacklog,checkpointDeferred atomic.Int64; checkpointCancel context.CancelFunc;checkpointDone chan struct{};checkpointErr atomic.Pointer[error]}
type EVRRecoveryReport struct{Indexed,Recovered,Partial,Quarantined int `json:",omitempty"`}

// All cooperating writers and recovery scans serialize through a SQLite
// BEGIN IMMEDIATE on the same independent index DB. No index row is inserted
// before the corresponding file and (on POSIX) directory have been synced.
func openEVRStore(root string)(*evrStore,error){
 dir:=root+".evidence"
 if err:=os.MkdirAll(dir,0700);err!=nil{return nil,err}
 info,err:=os.Lstat(dir);if err!=nil{return nil,err}
 if !info.IsDir()||info.Mode()&os.ModeSymlink!=0{return nil,errors.New("invalid evidence directory")}
 path:=filepath.Join(dir,"index.sqlite")
 if info,err:=os.Lstat(path);err==nil&&!info.Mode().IsRegular(){return nil,errors.New("invalid evidence index file")}else if err!=nil&&!os.IsNotExist(err){return nil,err}
 db,err:=sql.Open(driverName,fileURI(path)+fmt.Sprintf("?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)&_pragma=wal_autocheckpoint(%d)&_pragma=cache_size(-%d)",evrAutoCheckpointPages,evrWriterCacheKiB))
 if err!=nil{return nil,err}
 db.SetMaxOpenConns(1)
 if _,err:=db.Exec(evrIndexSchema+networkIndexSchema+faultWindowSchema+autoFaultSchema+evidenceSealSchema);err!=nil{db.Close();return nil,err}
 return &evrStore{db:db,dir:dir,volume:newEvidenceUID()},nil
}
func (s *evrStore) locked(ctx context.Context,fn func(*sql.Conn)error)error{
 start:=time.Now()
 c,err:=s.db.Conn(ctx);if err!=nil{return err};defer c.Close()
 var synchronous,foreign int
 if err:=c.QueryRowContext(ctx,"PRAGMA synchronous").Scan(&synchronous);err!=nil{return err}
 if err:=c.QueryRowContext(ctx,"PRAGMA foreign_keys").Scan(&foreign);err!=nil{return err}
 if synchronous!=2||foreign!=1{return errors.New("evidence index requires FULL synchronous and foreign keys")}
 if _,err:=c.ExecContext(ctx,"BEGIN IMMEDIATE");err!=nil{return err}
 s.beginNS.Add(time.Since(start).Nanoseconds())
 committed:=false
 defer func(){if !committed{c.ExecContext(context.Background(),"ROLLBACK")}}()
 if err:=fn(c);err!=nil{return err}
 checkpointStartCount:=s.checkpointStarted.Load()
 checkpointAtStart:=s.checkpointActive.Load()
 commitStart:=time.Now()
 _,err=c.ExecContext(ctx,"COMMIT")
 commitElapsed:=time.Since(commitStart).Nanoseconds()
 s.commitNS.Add(commitElapsed)
 s.commitCount.Add(1)
 atomicMax(&s.maxCommitNS,commitElapsed)
 if commitElapsed>=int64(50*time.Millisecond){
  s.slowCommits.Add(1)
  if checkpointAtStart||s.checkpointActive.Load()||s.checkpointStarted.Load()!=checkpointStartCount{s.slowCommitCheckpointOverlap.Add(1)}else{s.slowCommitNoOverlap.Add(1)}
  // A stat only on slow commits limits measurement overhead. The allocated
  // WAL size is not the live frame backlog or a physical disk reservation.
  if info,statErr:=os.Stat(filepath.Join(s.dir,"index.sqlite-wal"));statErr==nil{atomicMax(&s.maxObservedWALBytes,info.Size())}
 }
 if err!=nil{return fmt.Errorf("evidence index commit outcome uncertain: %w",err)}
 committed=true
 return nil
}
func syncEvidenceDir(dir string)error{
 // Windows directory-flush semantics require dedicated platform testing.
 if runtime.GOOS=="windows"{return nil}
 f,err:=os.Open(dir);if err!=nil{return err}
 return errors.Join(f.Sync(),f.Close())
}
// Bound decoded-record groups while amortizing durable commits under backlog.
// Larger evidence groups amortize FULL index commits under sustained load; ingress and byte limits remain bounded.
const evrGroupLimit = 6000
// Network groups retain a separate, smaller bound and the 16 MiB pipeline
// byte budget. Larger groups amortize FULL commits when ingress is backlogged.
const networkGroupLimit = 2500
const evrSegmentLimit = 500
type evrMeta struct{session int64;connection string}
func (s *evrStore) write(ctx context.Context,items []item)error{
 var batch []item
 for _,it:=range items{if it.evidenceUID!=(EvidenceUID{})&&it.capture==nil{batch=append(batch,it)}}
 if len(batch)==0{return nil}
 if len(batch)>evrGroupLimit{return fmt.Errorf("EVR group exceeds %d",evrGroupLimit)}
 started:=time.Now();defer func(){s.transactionNS.Add(time.Since(started).Nanoseconds())}()
 return s.locked(ctx,func(c *sql.Conn)error{
  if err:=requireEvidenceOpen(ctx,c);err!=nil{return err}
  for offset:=0;offset<len(batch);offset+=evrSegmentLimit{
   if err:=s.writeSegment(ctx,c,batch[offset:min(offset+evrSegmentLimit,len(batch))]);err!=nil{return errors.Join(err,syncEvidenceDir(s.dir))}
  }
  // Every segment file has been synced. Publish directory entries together
  // before the encompassing FULL index transaction can commit.
  return syncEvidenceDir(s.dir)
 })
}
func(s *evrStore)writeSegment(ctx context.Context,c *sql.Conn,batch []item)error{
  writeStart:=time.Now()
  file,bid:=newEvidenceUID(),newEvidenceUID()
  name:=file.String()+".mbraw";path:=filepath.Join(s.dir,name)
  f,err:=os.OpenFile(path,os.O_WRONLY|os.O_CREATE|os.O_EXCL,0600);if err!=nil{return err}
  defer f.Close()
  writer:=bufio.NewWriterSize(f,128<<10)
  if err:=writeEvidenceBytes(writer,evrHeader(s.volume,file,time.Now().UnixMilli()));err!=nil{return err}
  metadata:=map[string]evrMeta{}
  for i,it:=range batch{
   p:=it.p;dir:=byte(0);switch string(p.Dir){case "TX":dir=1;case "RX":dir=2;default:return errors.New("unknown evidence direction")}
   if err:=evrWriteBatchRecord(writer,bid,it.evidenceUID,uint64(i+1),p.Time.UnixNano(),dir,uint32(i),uint32(len(batch)),p.Raw);err!=nil{return err}
   metadata[it.evidenceUID.String()]=evrMeta{it.session,p.ConnectionID}
  }
  if err:=writer.Flush();err!=nil{return err}
  if err:=errors.Join(f.Sync(),f.Close());err!=nil{return err}
  s.writeNS.Add(time.Since(writeStart).Nanoseconds())
  scanStart:=time.Now()
  rows,result,err:=readEVRRows(ctx,path)
  s.scanNS.Add(time.Since(scanStart).Nanoseconds())
  if err!=nil{return err}
  if len(rows)!=len(batch){return errors.New("EVR live scan count mismatch")}
  indexStart:=time.Now()
  err=s.indexRows(ctx,c,name,rows,result,"INDEXED",metadata)
  s.indexNS.Add(time.Since(indexStart).Nanoseconds())
  return err
}
func readEVRRows(ctx context.Context,path string)([]EVRIndex,EVRScanResult,error){
 var rows []EVRIndex
 result,err:=ScanEVR1(ctx,path,func(row EVRIndex)error{
  if len(rows)>=500{return errors.New("live segment exceeds 500 records")}
  rows=append(rows,row);return nil
 })
 return rows,result,err
}
func (s *evrStore) indexRows(ctx context.Context,c *sql.Conn,name string,rows []EVRIndex,result EVRScanResult,status string,meta map[string]evrMeta)error{
 if len(rows)==0{return errors.New("no valid EVR records")}
 first,last:=rows[0],rows[len(rows)-1]
 if name!=first.FileUID+".mbraw"||first.BatchIndex!=0||last.BatchCount!=first.BatchCount{return errors.New("invalid live segment identity")}
 for _,row:=range rows{if row.BatchUID!=first.BatchUID||row.FileUID!=first.FileUID||row.VolumeUID!=first.VolumeUID{return errors.New("live segment must contain one batch")}}
 hash,size,err:=archiveDigest(ctx,filepath.Join(s.dir,name),evrMaxFile);if err!=nil{return err}
 if _,err:=c.ExecContext(ctx,"INSERT INTO evr_files VALUES(?,?,?,?,?,?,?,?,?)",first.FileUID,first.VolumeUID,name,size,result.ValidEnd,result.ValidEnd,len(rows),hash,status);err!=nil{return err}
 if _,err:=c.ExecContext(ctx,"INSERT INTO evr_batches VALUES(?,?,?,?,?,?,?,?)",first.BatchUID,first.FileUID,first.BatchCount,len(rows),first.BatchSHA256,first.RecordOffset,result.ValidEnd,time.Now().UnixMilli());err!=nil{return err}
 // Keep one transaction and the existing row/segment schema. Bound SQL
 // parameters to 960 (15 columns * 64), including recovery and its savepoint.
 const chunk = 64
 const prefix = "INSERT INTO evr_records VALUES "
 const values = "(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)"
 stmt,err:=c.PrepareContext(ctx,prefix+multiValues(values,chunk));if err!=nil{return err};defer stmt.Close()
 args:=make([]any,0,chunk*15)
 for offset:=0;offset<len(rows);offset+=chunk{
  end:=min(offset+chunk,len(rows))
  args=args[:0]
  for _,row:=range rows[offset:end]{
   data,err:=json.Marshal(row);if err!=nil{return err}
   var session,connection any
   if m,ok:=meta[row.CaptureUID];ok{session=m.session;connection=m.connection}
   args=append(args,row.CaptureUID,row.FileUID,row.BatchUID,row.Seq,row.RecordOffset,row.FileOffset,row.RecordLen,row.RawLen,row.CapturedAtNS,row.Direction,row.CRC,row.SHA256,session,connection,string(data))
  }
  if end-offset==chunk{_,err=stmt.ExecContext(ctx,args...)}else{_,err=c.ExecContext(ctx,prefix+multiValues(values,end-offset),args...)}
  if err!=nil{return err}
 }
 return nil
}
func (s *evrStore) issue(ctx context.Context,c *sql.Conn,name,reason string,missing uint32)error{
 if _,err:=c.ExecContext(ctx,"UPDATE evr_files SET status='QUARANTINED' WHERE name=?",name);err!=nil{return err}
 _,err:=c.ExecContext(ctx,"INSERT INTO evr_integrity_issues(name,reason,missing_records,observed_at_ms) VALUES(?,?,?,?)",name,reason,missing,time.Now().UnixMilli())
 return err
}

// RecoverEVREvidence is also usable offline, with the same cooperative lock.
// A valid complete orphan is indexed using original IDs; partial or conflicting
// files are retained. Association metadata absent from EVR1 remains NULL.
func RecoverEVREvidence(ctx context.Context,root string)(EVRRecoveryReport,error){
 s,err:=openEVRStore(root);if err!=nil{return EVRRecoveryReport{},err};defer s.db.Close()
 return s.recover(ctx)
}
func (s *evrStore) recover(ctx context.Context)(report EVRRecoveryReport,err error){
 err=s.locked(ctx,func(c *sql.Conn)error{
  entries,err:=os.ReadDir(s.dir);if err!=nil{return err}
  var sealed int
  if err:=c.QueryRowContext(ctx,"SELECT count(*) FROM evidence_seal").Scan(&sealed);err!=nil{return err}
  seen:=map[string]bool{}
  for _,entry:=range entries{
   name:=entry.Name();if !strings.HasSuffix(name,".mbraw"){continue}
   if err:=ctx.Err();err!=nil{return err}
   seen[name]=true
   path:=filepath.Join(s.dir,name)
   info,err:=os.Lstat(path);if err!=nil{return err}
   if !info.Mode().IsRegular(){if err:=s.issue(ctx,c,name,"NONREGULAR_FILE",0);err!=nil{return err};report.Quarantined++;continue}
   var status,storedHash,fileID string;var storedSize,storedCount int64
   err=c.QueryRowContext(ctx,"SELECT status,sha256,file_uid,size_bytes,record_count FROM evr_files WHERE name=?",name).Scan(&status,&storedHash,&fileID,&storedSize,&storedCount)
   exists:=err==nil
   if err!=nil&&!errors.Is(err,sql.ErrNoRows){return err}
   if status=="QUARANTINED"||status=="RECOVERED_PARTIAL"{report.Quarantined++;continue}
   rows,result,scanErr:=readEVRRows(ctx,path)
   if ctx.Err()!=nil{return ctx.Err()}
   if exists{
    hash,size,e:=archiveDigest(ctx,path,evrMaxFile)
    valid:=scanErr==nil&&e==nil&&hash==storedHash&&size==storedSize&&int64(len(rows))==storedCount
    if valid{
     var n int
     if err:=c.QueryRowContext(ctx,"SELECT count(*) FROM evr_records WHERE file_uid=?",fileID).Scan(&n);err!=nil{return err}
     valid=n==len(rows)
     for _,row:=range rows{
      data,_:=json.Marshal(row)
      if err:=c.QueryRowContext(ctx,"SELECT count(*) FROM evr_records WHERE capture_uid=? AND file_uid=? AND batch_uid=? AND record_seq=? AND record_offset=? AND file_offset=? AND record_len=? AND raw_len=? AND captured_at_ns=? AND direction=? AND payload_crc32c=? AND sha256=? AND record_json=?",row.CaptureUID,row.FileUID,row.BatchUID,row.Seq,row.RecordOffset,row.FileOffset,row.RecordLen,row.RawLen,row.CapturedAtNS,row.Direction,row.CRC,row.SHA256,string(data)).Scan(&n);err!=nil{return err}
      if n!=1{valid=false;break}
     }
     if len(rows)>0{
      first:=rows[0]
      if err:=c.QueryRowContext(ctx,"SELECT count(*) FROM evr_batches WHERE batch_uid=? AND file_uid=? AND expected_count=? AND indexed_count=? AND batch_sha256=? AND start_offset=? AND end_offset=?",first.BatchUID,fileID,first.BatchCount,len(rows),first.BatchSHA256,first.RecordOffset,result.ValidEnd).Scan(&n);err!=nil{return err}
      valid=valid&&n==1
     }
    }
    if !valid{if err:=s.issue(ctx,c,name,"INDEX_FILE_MISMATCH",result.MissingRecords);err!=nil{return err};report.Quarantined++}else{report.Indexed++}
    continue
   }
   if sealed!=0{
    var existing int
    if err:=c.QueryRowContext(ctx,"SELECT count(*) FROM evr_integrity_issues WHERE name=? AND reason='SEALED_ORPHAN'",name).Scan(&existing);err!=nil{return err}
    if existing==0{if err:=s.issue(ctx,c,name,"SEALED_ORPHAN",result.MissingRecords);err!=nil{return err}}
    report.Quarantined++;continue
   }
   if len(rows)==0||scanErr!=nil&&result.Issue==""{
    if err:=s.issue(ctx,c,name,"UNRECOVERABLE_SEGMENT",result.MissingRecords);err!=nil{return err};report.Quarantined++;continue
   }
   f,err:=os.OpenFile(path,os.O_RDWR,0);if err!=nil{return err}
   if err:=errors.Join(f.Sync(),f.Close());err!=nil{return err}
   if err:=syncEvidenceDir(s.dir);err!=nil{return err}
   state:="RECOVERED";if scanErr!=nil{state="RECOVERED_PARTIAL"}
   if _,err:=c.ExecContext(ctx,"SAVEPOINT recover_file");err!=nil{return err}
   if err:=s.indexRows(ctx,c,name,rows,result,state,nil);err!=nil{
    if _,e:=c.ExecContext(ctx,"ROLLBACK TO recover_file");e!=nil{return errors.Join(err,e)}
    if _,e:=c.ExecContext(ctx,"RELEASE recover_file");e!=nil{return errors.Join(err,e)}
    if e:=s.issue(ctx,c,name,"INDEX_CONFLICT",result.MissingRecords);e!=nil{return errors.Join(err,e)}
    report.Quarantined++;continue
   }
   if _,err:=c.ExecContext(ctx,"RELEASE recover_file");err!=nil{return err}
   if scanErr!=nil{
    if _,err:=c.ExecContext(ctx,"INSERT INTO evr_integrity_issues(name,reason,missing_records,observed_at_ms) VALUES(?,?,?,?)",name,result.Issue,result.MissingRecords,time.Now().UnixMilli());err!=nil{return err}
    report.Partial++
   }else{report.Recovered++}
  }
  rr,err:=c.QueryContext(ctx,"SELECT name FROM evr_files WHERE status!='QUARANTINED'");if err!=nil{return err}
  var missing []string
  for rr.Next(){var name string;if err:=rr.Scan(&name);err!=nil{rr.Close();return err};if !seen[name]{missing=append(missing,name)}}
  err=rr.Err();rr.Close();if err!=nil{return err}
  for _,name:=range missing{if err:=s.issue(ctx,c,name,"FILE_MISSING",0);err!=nil{return err};report.Quarantined++}
  if err:=s.checkNetwork(ctx,c);err!=nil{return err}
  var check string
  if err:=c.QueryRowContext(ctx,"PRAGMA quick_check").Scan(&check);err!=nil{return err}
  if check!="ok"{return errors.New("evidence index quick_check failed")}
  var violations int
  if err:=c.QueryRowContext(ctx,"SELECT count(*) FROM pragma_foreign_key_check").Scan(&violations);err!=nil{return err}
  if violations!=0{return errors.New("evidence index foreign key check failed")}
  return nil
 })
 return
}
