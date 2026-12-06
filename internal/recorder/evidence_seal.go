package recorder

import (
 "context"
 "database/sql"
 "errors"
 "fmt"
 "os"
 "path/filepath"
 "strings"
 "time"
)

const evidenceSealSchema=`
CREATE TABLE IF NOT EXISTS evidence_seal(
 singleton INTEGER PRIMARY KEY CHECK(singleton=1),
 sealed_at_ms INTEGER NOT NULL,
 segment_count INTEGER NOT NULL CHECK(segment_count>=0)
) STRICT;
`
var ErrEvidenceSealed=errors.New("evidence store sealed; use a new recorder root")
type EvidenceSeal struct{
 SealedAtMS int64 `json:"sealed_at_ms"`
 SegmentCount int64 `json:"segment_count"`
}
func requireEvidenceOpen(ctx context.Context,c *sql.Conn)error{
 var n int
 if err:=c.QueryRowContext(ctx,"SELECT count(*) FROM evidence_seal").Scan(&n);err!=nil{return err}
 if n!=0{return ErrEvidenceSealed}
 return nil
}

// SealEvidenceStore is explicitly offline. The cooperative index transaction
// excludes all current-format EVR and NETWORK writers and freeze operations.
// It does not lock legacy SQLite volumes or older software versions.
func SealEvidenceStore(ctx context.Context,root string)(EvidenceSeal,error){
 var out EvidenceSeal
 if _,err:=os.Stat(root+".evidence/index.sqlite");err!=nil{return out,err}
 s,err:=openEVRStore(root);if err!=nil{return out,err};defer s.db.Close()
 report,err:=s.recover(ctx);if err!=nil{return out,err}
 if report.Quarantined!=0||report.Partial!=0{return out,errors.New("unresolved evidence integrity issue")}
 err=s.locked(ctx,func(c *sql.Conn)error{
  var pending,issues int
  if err:=c.QueryRowContext(ctx,"SELECT count(*) FROM pending_fault_windows").Scan(&pending);err!=nil{return err}
  if pending!=0{return errors.New("pending fault windows prevent sealing")}
  if err:=c.QueryRowContext(ctx,"SELECT count(*) FROM evr_integrity_issues").Scan(&issues);err!=nil{return err}
  if issues!=0{return errors.New("integrity issues prevent sealing")}
  // Recheck the complete roster under the same lock used to publish the seal.
  rows,err:=c.QueryContext(ctx,"SELECT name,sha256,size_bytes,status FROM evr_files UNION ALL SELECT name,sha256,size_bytes,status FROM network_files")
  if err!=nil{return err}
  seen:=map[string]bool{}
  for rows.Next(){
   var name,hash,status string;var size int64
   if err:=rows.Scan(&name,&hash,&size,&status);err!=nil{rows.Close();return err}
   if seen[name]||!bundleNameValid("evidence/"+name)||(status!="INDEXED"&&status!="RECOVERED"){rows.Close();return errors.New("invalid evidence roster")}
   seen[name]=true
   path:=filepath.Join(s.dir,name)
   info,err:=os.Lstat(path);if err!=nil{rows.Close();return err}
   if !info.Mode().IsRegular(){rows.Close();return errors.New("nonregular evidence segment")}
   actual,n,err:=archiveDigest(ctx,path,evrMaxFile);if err!=nil{rows.Close();return err}
   if actual!=hash||n!=size{rows.Close();return fmt.Errorf("segment mismatch: %s",name)}
  }
  err=rows.Err();rows.Close();if err!=nil{return err}
  entries,err:=os.ReadDir(s.dir);if err!=nil{return err}
  for _,e:=range entries{
   if (strings.HasSuffix(e.Name(),".mbraw")||strings.HasSuffix(e.Name(),".pcapng"))&&!seen[e.Name()]{return errors.New("unindexed segment prevents sealing")}
  }
  // Verify existing frozen references before publishing the seal.
  var invalid int
  if err:=c.QueryRowContext(ctx,`SELECT count(*) FROM frozen_fault_segments p LEFT JOIN
   (SELECT 'EVR1' kind,name,sha256 FROM evr_files UNION ALL SELECT 'PCAPNG',name,sha256 FROM network_files) f
   ON f.kind=p.kind AND f.name=p.name AND f.sha256=p.segment_sha256 WHERE f.name IS NULL`).Scan(&invalid);err!=nil{return err}
  if invalid!=0{return errors.New("frozen segment reference mismatch")}
  if err:=c.QueryRowContext(ctx,`SELECT count(*) FROM frozen_fault_refs p LEFT JOIN
   (SELECT 'EVR1' kind,r.capture_uid,f.name,r.sha256 FROM evr_records r JOIN evr_files f ON f.file_uid=r.file_uid UNION ALL SELECT 'PCAPNG',capture_uid,name,sha256 FROM network_packets) f
   ON f.kind=p.kind AND f.capture_uid=p.capture_uid AND f.name=p.name AND f.sha256=p.payload_sha256 WHERE f.name IS NULL`).Scan(&invalid);err!=nil{return err}
  if invalid!=0{return errors.New("frozen packet reference mismatch")}
  out=EvidenceSeal{time.Now().UnixMilli(),int64(len(seen))}
  if _,err:=c.ExecContext(ctx,"INSERT INTO evidence_seal VALUES(1,?,?) ON CONFLICT(singleton) DO NOTHING",out.SealedAtMS,out.SegmentCount);err!=nil{return err}
  if err:=c.QueryRowContext(ctx,"SELECT sealed_at_ms,segment_count FROM evidence_seal WHERE singleton=1").Scan(&out.SealedAtMS,&out.SegmentCount);err!=nil{return err}
  if out.SegmentCount!=int64(len(seen)){return errors.New("sealed segment count mismatch")}
  return nil
 })
 return out,err
}
