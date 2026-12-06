package recorder

import (
 "context"
 "errors"
 "fmt"
 "io/fs"
 "math"
 "os"
 "path/filepath"
 "strings"
)

// Reserve the upper bounds of staging, compressed output, restored files and
// SQLite verification overhead. This is a conservative logical-byte estimate,
// not a reservation of filesystem free blocks or a cross-process disk quota.
const EvidenceArchiveReserveBytes int64=3*bundleMax+(64<<20)
type EvidenceSpacePlan struct{
 ByCategory map[string]int64 `json:"by_category"`
 UsedBytes int64 `json:"used_bytes"`
 LimitBytes int64 `json:"limit_bytes"`
 ArchiveReserveBytes int64 `json:"archive_reserve_bytes"`
 ArchiveAllowed bool `json:"archive_allowed"`
 ExternalCacheUnmeasured bool `json:"external_cache_unmeasured"`
}
func PlanEvidenceSpace(ctx context.Context,root string,limit int64)(EvidenceSpacePlan,error){
 p:=EvidenceSpacePlan{ByCategory:map[string]int64{},LimitBytes:limit,ArchiveReserveBytes:EvidenceArchiveReserveBytes,ExternalCacheUnmeasured:true}
 if limit<=0{return p,errors.New("positive logical space budget required")}
 root,err:=filepath.Abs(root);if err!=nil{return p,err}
 parent:=filepath.Dir(root);base:=filepath.Base(root)
 normal,daily:=&Recorder{root:root},&Recorder{root:root,daily:true}
 add:=func(category string,size int64)error{
  if size<0||p.UsedBytes>math.MaxInt64-size{return errors.New("evidence size overflow")}
  p.UsedBytes+=size;p.ByCategory[category]+=size;return nil
 }
 entries,err:=os.ReadDir(parent);if err!=nil{return p,err}
 for _,entry:=range entries{
  if err:=ctx.Err();err!=nil{return p,err}
  name:=entry.Name();path:=filepath.Join(parent,name)
  category:=""
  switch name{
  case base+".evidence":category="external_evidence"
  case base+".archives",base+".sealed-archives":category="archives_and_staging"
  case base+".restore-cache":category="managed_restore_cache"
  default:
   bare:=name
   for _,suffix:=range []string{"-wal","-shm","-journal"}{
    if strings.HasSuffix(bare,suffix){bare=strings.TrimSuffix(bare,suffix);break}
   }
   _,n:=normal.fileIndex(filepath.Join(parent,bare));_,d:=daily.fileIndex(filepath.Join(parent,bare))
   if n||d||bare==base+".volumes.sqlite"{category="sqlite_and_sidecars"}else if strings.HasPrefix(name,base+".capture-gaps-")&&strings.HasSuffix(name,".jsonl"){category="emergency_gap_logs"}
  }
  if category==""{continue}
  err:=filepath.WalkDir(path,func(path string,de fs.DirEntry,walkErr error)error{
   if walkErr!=nil{return walkErr};if err:=ctx.Err();err!=nil{return err}
   if de.Type()&os.ModeSymlink!=0{return fmt.Errorf("symlink in managed storage: %s",path)}
   if de.IsDir(){return nil}
   info,err:=de.Info();if err!=nil{return err}
   if !info.Mode().IsRegular(){return fmt.Errorf("nonregular managed file: %s",path)}
   // Frozen windows reference already-counted segment files. Do not add
   // their logical payload twice; the index itself is counted here.
   return add(category,info.Size())
  })
  if err!=nil{return p,err}
 }
 p.ArchiveAllowed=p.UsedBytes<=limit&&p.ArchiveReserveBytes<=limit-p.UsedBytes
 return p,nil
}
