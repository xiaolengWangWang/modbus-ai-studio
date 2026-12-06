package recorder

import (
 "database/sql"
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
`

// The catalog is separate from packet volumes and uses SQLite transactions,
// rather than a non-atomic overwritten JSON file. Published volumes are not
// exclusive active leases: existing multi-process recording remains supported.
func (r *Recorder) catalogPath() string {return r.root+".volumes.sqlite"}
func (r *Recorder) openCatalog()(*sql.DB,error){
 db,err:=sql.Open(driverName,fileURI(r.catalogPath())+"?_pragma=busy_timeout(5000)&_pragma=synchronous(FULL)")
 if err!=nil{return nil,err}
 db.SetMaxOpenConns(1)
 if _,err:=db.Exec(catalogSchema);err!=nil{db.Close();return nil,err}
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
  if state=="PUBLISHED"&&!seen[name]{return nil,fmt.Errorf("published recorder volume missing: %s",name)}
 }
 return out,nil
}
