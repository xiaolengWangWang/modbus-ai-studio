package recorder

import (
 "context"
 "crypto/rand"
 "database/sql"
 "errors"
 "fmt"
 "os"
 "path/filepath"
 "time"
)

const SnapshotRetentionCount = 10

type SnapshotArchiveEntry struct {
 ArchiveID, SourceName, RelativePath, SHA256, DatabaseSHA256 string
 SourceGeneration, VerifiedAt int64
}

func (r *Recorder) snapshotDir() string { return r.root+".archives" }

func (r *Recorder) SnapshotArchives() ([]SnapshotArchiveEntry,error) {
 db,err:=r.openCatalog();if err!=nil{return nil,err};defer db.Close()
 rows,err:=db.Query("SELECT archive_uid,source_name,relative_path,archive_sha256,database_sha256,source_generation,verified_at FROM snapshot_archives ORDER BY verified_at DESC,archive_uid DESC")
 if err!=nil{return nil,err};defer rows.Close()
 var out []SnapshotArchiveEntry
 for rows.Next(){
  var a SnapshotArchiveEntry
  if err:=rows.Scan(&a.ArchiveID,&a.SourceName,&a.RelativePath,&a.SHA256,&a.DatabaseSHA256,&a.SourceGeneration,&a.VerifiedAt);err!=nil{return nil,err}
  out=append(out,a)
 }
 return out,rows.Err()
}

// SnapshotRetentionCandidates reports older verified backups; it never deletes
// archives or source volumes. Snapshot backups cannot prove a source is sealed.
func (r *Recorder) SnapshotRetentionCandidates() ([]SnapshotArchiveEntry,error) {
 entries,err:=r.SnapshotArchives();if err!=nil{return nil,err}
 if len(entries)<=SnapshotRetentionCount{return nil,nil}
 return entries[SnapshotRetentionCount:],nil
}

// ArchivePendingSnapshots takes at most limit verified snapshot backups of
// previously published volumes. Pending checkpoint is retained, since other
// processes may still be writing. Interrupted or competing attempts can leave
// orphan snapshots; these are deliberately not removed or trusted automatically.
func (r *Recorder) ArchivePendingSnapshots(ctx context.Context,limit int)([]SnapshotArchiveEntry,error){
 if limit<=0||limit>10{return nil,errors.New("snapshot batch limit must be 1..10")}
 states,err:=r.VolumeStates();if err!=nil{return nil,err}
 existing,err:=r.SnapshotArchives();if err!=nil{return nil,err}
 type generation struct{name string; at int64}
 done:=map[generation]SnapshotArchiveEntry{}
 for _,a:=range existing{
  if filepath.Base(a.RelativePath)!=a.RelativePath{return nil,errors.New("invalid registered archive filename")}
  done[generation{a.SourceName,a.SourceGeneration}]=a
 }
 var out []SnapshotArchiveEntry
 for _,s:=range states{
  if len(out)>=limit{break}
  if err:=ctx.Err();err!=nil{return out,err}
  if s.State!="PUBLISHED"||!s.CheckpointPending{continue}
  if a,ok:=done[generation{s.Name,s.UpdatedAt}];ok{
   // A missing registered archive must not be silently treated as a
   // successful backup or overwritten with a later source snapshot.
   info,err:=os.Lstat(filepath.Join(r.snapshotDir(),a.RelativePath))
   if err!=nil{return out,fmt.Errorf("registered snapshot unavailable: %w",err)}
   if !info.Mode().IsRegular()||info.Size()==0{return out,errors.New("registered snapshot is not a nonempty regular file")}
   continue
  }
  if filepath.Base(s.Name)!=s.Name{return out,errors.New("invalid source volume name")}
  source:=filepath.Join(filepath.Dir(r.root),s.Name)
  if _,ok:=r.fileIndex(source);!ok{return out,errors.New("invalid source volume")}
  // Do not archive this recorder's currently selected file. Other processes
  // may still write an older volume, so the result remains a snapshot only.
  if source==r.Path(){continue}
  info,err:=os.Lstat(source);if err!=nil{return out,err}
  if !info.Mode().IsRegular(){return out,errors.New("snapshot source is not a regular file")}
  if err:=os.MkdirAll(r.snapshotDir(),0700);err!=nil{return out,err}
  dirInfo,err:=os.Lstat(r.snapshotDir());if err!=nil{return out,err}
  if !dirInfo.IsDir()||dirInfo.Mode()&os.ModeSymlink!=0{return out,errors.New("invalid snapshot directory")}
  relative:=rand.Text()+".tar.gz"
  destination:=filepath.Join(r.snapshotDir(),relative)
  result,err:=CreateSnapshotArchive(ctx,source,destination);if err!=nil{return out,err}
  a:=SnapshotArchiveEntry{ArchiveID:result.Manifest.ArchiveID,SourceName:s.Name,SourceGeneration:s.UpdatedAt,RelativePath:relative,SHA256:result.SHA256,DatabaseSHA256:result.Manifest.SHA256,VerifiedAt:time.Now().UnixMilli()}
  registered,err:=r.registerSnapshot(ctx,a)
  if err!=nil{return out,err}
  if registered{out=append(out,a)}
 }
 return out,nil
}
func (r *Recorder) registerSnapshot(ctx context.Context,a SnapshotArchiveEntry)(bool,error){
 db,err:=r.openCatalog();if err!=nil{return false,err};defer db.Close()
 result,err:=db.ExecContext(ctx,"INSERT INTO snapshot_archives(archive_uid,source_name,source_generation,relative_path,archive_sha256,database_sha256,verified_at) VALUES(?,?,?,?,?,?,?) ON CONFLICT(source_name,source_generation) DO NOTHING",a.ArchiveID,a.SourceName,a.SourceGeneration,a.RelativePath,a.SHA256,a.DatabaseSHA256,a.VerifiedAt)
 if err!=nil{return false,err}
 n,err:=result.RowsAffected();return n==1,err
}

// ArchiveMaintenanceError exposes the last background snapshot failure.
func (r *Recorder) ArchiveMaintenanceError()error{
 if e:=r.archiveErr.Load();e!=nil{return *e};return nil
}
func (r *Recorder) startSnapshotMaintenance(){
 ctx,cancel:=context.WithCancel(context.Background())
 r.archiveCancel=cancel;r.archiveDone=make(chan struct{})
 go func(){
  defer close(r.archiveDone)
  ticker:=time.NewTicker(time.Minute);defer ticker.Stop()
  for {
   attempt,stop:=context.WithTimeout(ctx,2*time.Minute)
   _,err:=r.ArchivePendingSnapshots(attempt,1)
   stop()
   if err!=nil&&!errors.Is(err,context.Canceled){
    e:=fmt.Errorf("snapshot maintenance: %w",err);var stored error=e;r.archiveErr.Store(&stored)
   }else if err==nil{r.archiveErr.Store(nil)}
   select{case <-ctx.Done():return;case <-ticker.C:}
  }
 }()
}

const RestoreCacheCount = 3

type restoreCacheEntry struct {path,hash string; used uint64}
type RestoreCache struct {
 mu chan struct{}
 dir string
 entries map[string]restoreCacheEntry
 clock uint64
 closed bool
}

// NewRestoreCache owns a private temporary directory. All reads and eviction
// are serialized, so a cached file is never evicted during its callback.
func NewRestoreCache(parent string)(*RestoreCache,error){
 dir,err:=os.MkdirTemp(parent,"modbus-restore-");if err!=nil{return nil,err}
 c:=&RestoreCache{dir:dir,entries:map[string]restoreCacheEntry{},mu:make(chan struct{},1)}
 c.mu<-struct{}{}
 return c,nil
}
func (c *RestoreCache) lock(ctx context.Context)error{
 select{case <-ctx.Done():return ctx.Err();case <-c.mu:return nil}
}
func (c *RestoreCache) unlock(){c.mu<-struct{}{}}

// WithRead pins a verified SQLite file for a read-only callback. The callback
// must consume and close its rows and must not retain the DB or reenter cache.
func (c *RestoreCache) WithRead(ctx context.Context,archive,expectedSHA string,fn func(*sql.DB)error)error{
 if fn==nil{return errors.New("nil cache reader")}
 if err:=c.lock(ctx);err!=nil{return err};defer c.unlock()
 if c.closed{return errors.New("restore cache closed")}
 if err:=ctx.Err();err!=nil{return err}
 key,err:=normalizeArchiveSHA(expectedSHA);if err!=nil{return err}
 e,ok:=c.entries[key]
 if ok{
  got,_,err:=archiveDigest(ctx,e.path,archiveMaxDB)
  if ctx.Err()!=nil{return ctx.Err()}
  if err!=nil||got!=e.hash{
   if err:=os.Remove(e.path);err!=nil&&!os.IsNotExist(err){return err}
   delete(c.entries,key);ok=false
  }
 }
 if !ok{
  path:=filepath.Join(c.dir,key+".sqlite3")
  result,err:=RestoreSnapshotArchive(ctx,archive,key,path);if err!=nil{return err}
  if len(c.entries)>=RestoreCacheCount{
   oldest:="";var use uint64
   for k,v:=range c.entries{if oldest==""||v.used<use{oldest,use=k,v.used}}
   if err:=os.Remove(c.entries[oldest].path);err!=nil{_ = os.Remove(path);return err}
   delete(c.entries,oldest)
  }
  e=restoreCacheEntry{path:path,hash:result.Manifest.SHA256}
 }
 c.clock++;e.used=c.clock;c.entries[key]=e
 db,err:=readDatabase(e.path);if err!=nil{return err}
 defer db.Close()
 return fn(db)
}
func (c *RestoreCache) Close()error{
 if err:=c.lock(context.Background());err!=nil{return err};defer c.unlock()
 c.closed=true
 return os.RemoveAll(c.dir)
}

// SearchArchiveEvents uses a verified cached snapshot, without retaining a
// reader after the callback. Returned rows never include raw bytes.
func (c *RestoreCache) SearchArchiveEvents(ctx context.Context,archive,sha string,f UnifiedFilter,term string)(id string,events []UnifiedEvent,err error){
 err=c.WithRead(ctx,archive,sha,func(db *sql.DB)error{
  v,e:=eventVolumeFromDB(db);if e!=nil{return e}
  id=v.ID
  if term==""{events,e=v.QueryEventsCursor(ctx,f)}else{events,e=v.SearchEventsFTS(ctx,f,term)}
  return e
 })
 return
}
