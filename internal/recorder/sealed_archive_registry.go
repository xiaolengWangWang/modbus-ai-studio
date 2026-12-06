package recorder

import (
 "context"
 "crypto/rand"
 "crypto/sha256"
 "database/sql"
 "encoding/hex"
 "encoding/json"
 "errors"
 "fmt"
 "os"
 "path/filepath"
 "strings"
 "strconv"
 "time"
)

type SealedEvidenceArchive struct {
 UID string `json:"archive_uid"`
 SourceName string `json:"source_name"`
 Seal EvidenceSeal `json:"seal"`
 RelativePath string `json:"relative_path"`
 SHA256 string `json:"archive_sha256"`
 ManifestSHA256 string `json:"manifest_sha256"`
 Size int64 `json:"archive_size_bytes"`
 VerifiedAt int64 `json:"verified_at_ms"`
 Status string `json:"status"`
}
type EvidenceRetentionEntry struct {
 Archive SealedEvidenceArchive `json:"archive"`
 Decision string `json:"decision"`
 Reason string `json:"reason"`
}
const EvidenceRetentionCount=10

func sealedArchiveDir(root string)string{return root+".sealed-archives"}
func checkSealedArchiveDir(dir string)error{
 info,err:=os.Lstat(dir);if err!=nil{return err}
 if !info.IsDir()||info.Mode()&os.ModeSymlink!=0{return errors.New("invalid sealed archive directory")}
 return nil
}
func readEvidenceSeal(ctx context.Context,db *sql.DB)(EvidenceSeal,error){
 var seal EvidenceSeal
 if err:=db.QueryRowContext(ctx,"SELECT sealed_at_ms,segment_count FROM evidence_seal WHERE singleton=1").Scan(&seal.SealedAtMS,&seal.SegmentCount);err!=nil{return seal,err}
 return seal,nil
}
func manifestDigest(m EvidenceBundleManifest)(string,error){
 data,err:=json.Marshal(m);if err!=nil{return "",err}
 h:=sha256.Sum256(data);return hex.EncodeToString(h[:]),nil
}

// RegisterSealedEvidenceArchive requires offline, explicitly sealed evidence.
// Publication precedes registration. Interrupted operations may leave an
// unregistered archive, which is never silently trusted or deleted.
func RegisterSealedEvidenceArchive(ctx context.Context,root,source string)(SealedEvidenceArchive,error){
 var a SealedEvidenceArchive
 root,err:=filepath.Abs(root);if err!=nil{return a,err}
 source,err=filepath.Abs(source);if err!=nil{return a,err}
 r:=&Recorder{root:root}
 files,err:=r.Files();if err!=nil{return a,err}
 known:=false
 for _,p:=range files{if p==source{known=true;break}}
 if !known{return a,errors.New("source is not a published recorder volume")}
 info,err:=os.Lstat(source);if err!=nil{return a,err}
 if !info.Mode().IsRegular(){return a,errors.New("invalid recorder volume")}
 db,err:=readDatabase(root+".evidence/index.sqlite");if err!=nil{return a,err}
 a.Seal,err=readEvidenceSeal(ctx,db);err=errors.Join(err,db.Close())
 if err!=nil{return a,fmt.Errorf("sealed evidence required: %w",err)}
 // Revalidate the existing seal before the bundle; this is not automatic sealing.
 verifiedSeal,err:=SealEvidenceStore(ctx,root);if err!=nil{return a,err}
 if verifiedSeal!=a.Seal{return a,errors.New("seal changed")}
 dir:=sealedArchiveDir(root)
 if err:=os.MkdirAll(dir,0700);err!=nil{return a,err}
 if err:=checkSealedArchiveDir(dir);err!=nil{return a,err}
 if value:=os.Getenv("MODBUS_EVIDENCE_BUDGET_BYTES");value!=""{
  limit,err:=strconv.ParseInt(value,10,64);if err!=nil||limit<=0{return a,errors.New("invalid evidence space budget")}
  budget,err:=PlanEvidenceSpace(ctx,root,limit);if err!=nil{return a,err}
  if !budget.ArchiveAllowed{return a,errors.New("configured evidence budget cannot accommodate archive staging and verification")}
 }
 a.UID=rand.Text();a.RelativePath=a.UID+".tar.gz";a.SourceName=filepath.Base(source)
 path:=filepath.Join(dir,a.RelativePath)
 bundle,err:=CreateEvidenceBundle(ctx,root,source,path);if err!=nil{return a,err}
 a.SHA256=bundle.SHA256
 a.ManifestSHA256,err=manifestDigest(bundle.Manifest);if err!=nil{return a,err}
 if int64(len(bundle.Manifest.Files)-2)!=a.Seal.SegmentCount{return a,errors.New("bundle does not cover sealed segment roster")}
 // A full independent restore checks indexes and all segment contents before
 // the catalog can mark VERIFIED. Only our own private scratch tree is removed.
 scratch,err:=os.MkdirTemp(dir,".registration-check-");if err!=nil{return a,err}
 defer os.RemoveAll(scratch)
 destination:=filepath.Join(scratch,"restored")
 if _,err:=RestoreEvidenceBundle(ctx,path,a.SHA256,destination);err!=nil{return a,err}
 restored,err:=readDatabase(filepath.Join(destination,"data","evidence","index.sqlite"));if err!=nil{return a,err}
 actual,err:=readEvidenceSeal(ctx,restored);err=errors.Join(err,restored.Close())
 if err!=nil{return a,err}
 if actual!=a.Seal{return a,errors.New("restored seal mismatch")}
 hash,size,err:=archiveDigest(ctx,path,bundleMax+(16<<20));if err!=nil{return a,err}
 if hash!=a.SHA256{return a,errors.New("archive changed after verification")}
 a.Size=size;a.VerifiedAt=time.Now().UnixMilli();a.Status="VERIFIED"
 if err:=syncEvidenceDir(dir);err!=nil{return a,err}
 cat,err:=r.openCatalog();if err!=nil{return a,err};defer cat.Close()
 tx,err:=cat.BeginTx(ctx,nil);if err!=nil{return a,err};defer tx.Rollback()
 if _,err:=tx.ExecContext(ctx,"INSERT INTO sealed_evidence_archives VALUES(?,?,?,?,?,?,?,?,?,?)",a.UID,a.SourceName,a.Seal.SealedAtMS,a.Seal.SegmentCount,a.RelativePath,a.SHA256,a.ManifestSHA256,a.Size,a.VerifiedAt,a.Status);err!=nil{return a,err}
 for _,item:=range bundle.Manifest.Files{
  if _,err:=tx.ExecContext(ctx,"INSERT INTO sealed_evidence_archive_items VALUES(?,?,?,?)",a.UID,item.Name,item.Size,item.SHA256);err!=nil{return a,err}
 }
 if err:=tx.Commit();err!=nil{return a,err}
 return a,nil
}

// PlanEvidenceRetention is deliberately non-destructive. Retain at least the
// newest ten verified archives plus one for each source/seal. Frozen evidence,
// pending windows, unresolved gaps/issues and any missing/corrupt archive
// prevent even a manual-review recommendation. Reader and diagnostic leases
// are not yet comprehensive: no source or archive deletion is authorized.
func PlanEvidenceRetention(ctx context.Context,root string)([]EvidenceRetentionEntry,error){
 root,err:=filepath.Abs(root);if err!=nil{return nil,err}
 r:=&Recorder{root:root}
 db,err:=r.openCatalog();if err!=nil{return nil,err};defer db.Close()
 rows,err:=db.QueryContext(ctx,"SELECT archive_uid,source_name,sealed_at_ms,segment_count,relative_path,archive_sha256,manifest_sha256,archive_size_bytes,verified_at_ms,status FROM sealed_evidence_archives ORDER BY verified_at_ms DESC,archive_uid DESC");if err!=nil{return nil,err}
 var entries []EvidenceRetentionEntry
 for rows.Next(){
  var a SealedEvidenceArchive
  if err:=rows.Scan(&a.UID,&a.SourceName,&a.Seal.SealedAtMS,&a.Seal.SegmentCount,&a.RelativePath,&a.SHA256,&a.ManifestSHA256,&a.Size,&a.VerifiedAt,&a.Status);err!=nil{rows.Close();return nil,err}
  entries=append(entries,EvidenceRetentionEntry{Archive:a})
 }
 err=rows.Err();rows.Close();if err!=nil{return nil,err}
 if len(entries)==0{return entries,nil}
 dir:=sealedArchiveDir(root)
 if err:=checkSealedArchiveDir(dir);err!=nil{return nil,err}
 evidence,err:=readDatabase(root+".evidence/index.sqlite");if err!=nil{return nil,err};defer evidence.Close()
 seal,err:=readEvidenceSeal(ctx,evidence);if err!=nil{return nil,err}
 var held int
 if err:=evidence.QueryRowContext(ctx,"SELECT (SELECT count(*) FROM pending_fault_windows)+(SELECT count(*) FROM frozen_fault_windows)+(SELECT count(*) FROM evr_integrity_issues)").Scan(&held);err!=nil{return nil,err}
 var gaps int
 if err:=db.QueryRowContext(ctx,"SELECT count(*) FROM capture_gap_ledger").Scan(&gaps);err!=nil{return nil,err}
 emergency,err:=filepath.Glob(root+".capture-gaps-*.jsonl");if err!=nil{return nil,err}
 for _,e:=range entries{
  a:=e.Archive
  if a.Seal!=seal||a.Status!="VERIFIED"||filepath.Base(a.RelativePath)!=a.RelativePath||a.RelativePath!=a.UID+".tar.gz"||!strings.HasSuffix(a.RelativePath,".tar.gz"){return nil,errors.New("invalid archived seal or path")}
  path:=filepath.Join(dir,a.RelativePath)
  info,err:=os.Lstat(path);if err!=nil{return nil,err}
  if !info.Mode().IsRegular()||info.Size()!=a.Size{return nil,errors.New("registered archive unavailable")}
  verified,err:=VerifyEvidenceBundle(ctx,path,a.SHA256);if err!=nil{return nil,err}
  mh,err:=manifestDigest(verified.Manifest);if err!=nil{return nil,err}
  if mh!=a.ManifestSHA256{return nil,errors.New("registered manifest mismatch")}
  if err:=verifyRegisteredItems(ctx,db,a.UID,verified.Manifest);err!=nil{return nil,err}
 }
 seen:=map[string]bool{}
 for i:=range entries{
  e:=&entries[i];key:=e.Archive.SourceName
  first:=!seen[key];seen[key]=true
  e.Decision="KEEP"
  var holds int
  if err:=db.QueryRowContext(ctx,"SELECT count(*) FROM sealed_archive_holds WHERE archive_uid=?",e.Archive.UID).Scan(&holds);err!=nil{return nil,err}
  switch{
  case holds>0:e.Reason="ARCHIVE_REFERENCE_HOLD"
  case held>0||gaps>0||len(emergency)>0:e.Reason="FAULT_OR_GAP_HOLD"
  case i<EvidenceRetentionCount:e.Reason="NEWEST_VERIFIED_10"
  case first:e.Reason="LAST_VERIFIED_FOR_SOURCE"
  default:e.Decision="REVIEW_ONLY";e.Reason="READER_AND_DIAGNOSTIC_LEASES_UNPROVEN"
  }
 }
 return entries,nil
}
