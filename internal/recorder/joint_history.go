package recorder

import (
 "context"
 "database/sql"
 "errors"
 "fmt"
 "os"
 "path/filepath"
)

// SearchHistoryWithSnapshots explicitly substitutes the newest registered
// snapshot for each noncurrent source that has one. This avoids duplicate
// volume identities and never implicitly claims a snapshot is current data.
// The active volume and remaining local files are queried normally.
// Missing published sources still fail the Files integrity check.
func (r *Recorder) SearchHistoryWithSnapshots(ctx context.Context,f UnifiedFilter,term string,cursor *MultiVolumeCursor)(VolumeSearchPage,error){
 files,err:=r.Files();if err!=nil{return VolumeSearchPage{},err}
 entries,err:=r.SnapshotArchives();if err!=nil{return VolumeSearchPage{},err}
 newest:=map[string]SnapshotArchiveEntry{}
 for _,a:=range entries{
  if filepath.Base(a.SourceName)!=a.SourceName||filepath.Base(a.RelativePath)!=a.RelativePath||a.RelativePath=="."||a.RelativePath==".."{
   return VolumeSearchPage{},errors.New("invalid registered archive path")
  }
  if _,ok:=newest[a.SourceName];!ok{newest[a.SourceName]=a}
 }
 if len(files)<1||len(files)>MaxSearchVolumes{return VolumeSearchPage{},fmt.Errorf("select 1..%d volumes",MaxSearchVolumes)}
 cache,err:=NewRestoreCache("");if err!=nil{return VolumeSearchPage{},err}
 defer cache.Close()
 current:=r.Path()
 var sources []eventSearchSource
 for _,path:=range files{
  a,ok:=newest[filepath.Base(path)]
  if !ok||path==current{sources=append(sources,fileSearchSource(path));continue}
  archive:=filepath.Join(r.snapshotDir(),a.RelativePath)
  sources=append(sources,eventSearchSource{
   name:a.SourceName+" [snapshot "+a.ArchiveID+"]",
   key:"archive:"+a.ArchiveID+":"+a.SHA256,
   read:func(ctx context.Context,fn func(*UnifiedVolume)error)error{
    info,err:=os.Lstat(archive);if err!=nil{return err}
    if !info.Mode().IsRegular(){return errors.New("archive must be a regular file")}
    return cache.WithRead(ctx,archive,a.SHA256,func(db *sql.DB)error{
     v,err:=eventVolumeFromDB(db);if err!=nil{return err}
     return fn(v)
    })
   },
  })
 }
 return searchSources(ctx,sources,f,term,cursor)
}
