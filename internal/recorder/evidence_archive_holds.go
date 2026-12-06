package recorder

import (
 "context"
 "crypto/rand"
 "database/sql"
 "errors"
 "os"
 "path/filepath"
 "time"
)

type EvidenceArchiveHold struct{
 UID string `json:"hold_uid"`
 ArchiveUID string `json:"archive_uid"`
 Kind string `json:"kind"`
 CreatedAt int64 `json:"created_at_ms"`
}

// Persistent holds intentionally have no automatic expiry: an abandoned
// reader/diagnostic reference needs explicit review, not time-based removal.
func HoldEvidenceArchive(ctx context.Context,root,archiveUID,kind string)(EvidenceArchiveHold,error){
 var h EvidenceArchiveHold
 if kind!="READER"&&kind!="DIAGNOSTIC"&&kind!="MANUAL"{return h,errors.New("invalid archive hold kind")}
 r:=&Recorder{root:root}
 db,err:=r.openCatalog();if err!=nil{return h,err};defer db.Close()
 h=EvidenceArchiveHold{rand.Text(),archiveUID,kind,time.Now().UnixMilli()}
 res,err:=db.ExecContext(ctx,"INSERT INTO sealed_archive_holds SELECT ?,archive_uid,?,? FROM sealed_evidence_archives WHERE archive_uid=? AND status='VERIFIED'",h.UID,h.Kind,h.CreatedAt,archiveUID)
 if err!=nil{return EvidenceArchiveHold{},err}
 n,err:=res.RowsAffected();if err!=nil{return EvidenceArchiveHold{},err}
 if n!=1{return EvidenceArchiveHold{},errors.New("verified archive not found")}
 return h,nil
}
func ReleaseEvidenceArchiveHold(ctx context.Context,root,holdUID string)error{
 r:=&Recorder{root:root}
 db,err:=r.openCatalog();if err!=nil{return err};defer db.Close()
 res,err:=db.ExecContext(ctx,"DELETE FROM sealed_archive_holds WHERE hold_uid=?",holdUID);if err!=nil{return err}
 n,err:=res.RowsAffected();if err!=nil{return err}
 if n!=1{return errors.New("archive hold not found")}
 return nil
}
func ListEvidenceArchiveHolds(ctx context.Context,root string)([]EvidenceArchiveHold,error){
 r:=&Recorder{root:root}
 db,err:=r.openCatalog();if err!=nil{return nil,err};defer db.Close()
 rows,err:=db.QueryContext(ctx,"SELECT hold_uid,archive_uid,kind,created_at_ms FROM sealed_archive_holds ORDER BY created_at_ms,hold_uid")
 if err!=nil{return nil,err};defer rows.Close()
 var out []EvidenceArchiveHold
 for rows.Next(){var h EvidenceArchiveHold;if err:=rows.Scan(&h.UID,&h.ArchiveUID,&h.Kind,&h.CreatedAt);err!=nil{return nil,err};out=append(out,h)}
 return out,rows.Err()
}
func verifyRegisteredItems(ctx context.Context,db *sql.DB,id string,m EvidenceBundleManifest)error{
 expected:=map[string]EvidenceBundleFile{}
 for _,f:=range m.Files{expected[f.Name]=f}
 rows,err:=db.QueryContext(ctx,"SELECT relative_path,size_bytes,sha256 FROM sealed_evidence_archive_items WHERE archive_uid=?",id)
 if err!=nil{return err};defer rows.Close()
 for rows.Next(){
  var f EvidenceBundleFile
  if err:=rows.Scan(&f.Name,&f.Size,&f.SHA256);err!=nil{return err}
  if known,ok:=expected[f.Name];!ok||known!=f{return errors.New("registered archive item mismatch")}
  delete(expected,f.Name)
 }
 if err:=rows.Err();err!=nil{return err}
 if len(expected)!=0{return errors.New("registered archive items missing")}
 return nil
}
// WithRegisteredEvidenceRead holds the archive across verification, restore
// and the complete callback lifetime. Callback must not retain the temp path
// or open handles. A crash leaves the hold for explicit operator review.
func WithRegisteredEvidenceRead(ctx context.Context,root,archiveUID string,fn func(string)error)(err error){
 if fn==nil{return errors.New("nil registered evidence reader")}
 hold,err:=HoldEvidenceArchive(ctx,root,archiveUID,"READER");if err!=nil{return err}
 defer func(){
  releaseCtx,cancel:=context.WithTimeout(context.Background(),5*time.Second);defer cancel()
  err=errors.Join(err,ReleaseEvidenceArchiveHold(releaseCtx,root,hold.UID))
 }()
 r:=&Recorder{root:root}
 db,err:=r.openCatalog();if err!=nil{return err}
 var relative,hash,manifest string
 err=db.QueryRowContext(ctx,"SELECT relative_path,archive_sha256,manifest_sha256 FROM sealed_evidence_archives WHERE archive_uid=? AND status='VERIFIED'",archiveUID).Scan(&relative,&hash,&manifest)
 err=errors.Join(err,db.Close());if err!=nil{return err}
 if filepath.Base(relative)!=relative||relative!=archiveUID+".tar.gz"{return errors.New("invalid registered archive path")}
 dir:=sealedArchiveDir(root)
 if err:=checkSealedArchiveDir(dir);err!=nil{return err}
 path:=filepath.Join(dir,relative)
 info,err:=os.Lstat(path);if err!=nil{return err};if !info.Mode().IsRegular(){return errors.New("invalid archive file")}
 scratch,err:=os.MkdirTemp(dir,".reader-restore-");if err!=nil{return err}
 defer func(){err=errors.Join(err,os.RemoveAll(scratch))}()
 dest:=filepath.Join(scratch,"restored")
 result,err:=RestoreEvidenceBundle(ctx,path,hash,dest);if err!=nil{return err}
 actual,err:=manifestDigest(result.Manifest);if err!=nil{return err};if actual!=manifest{return errors.New("registered manifest mismatch")}
 check,err:=r.openCatalog();if err!=nil{return err}
 err=verifyRegisteredItems(ctx,check,archiveUID,result.Manifest);err=errors.Join(err,check.Close());if err!=nil{return err}
 return fn(filepath.Join(dest,"data"))
}
