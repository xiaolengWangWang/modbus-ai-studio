package recorder

import (
 "archive/tar"
 "compress/gzip"
 "context"
 "crypto/sha256"
 "database/sql"
 "encoding/hex"
 "encoding/json"
 "errors"
 "fmt"
 "io"
 "os"
 "path/filepath"
 "strings"
 "time"
)

const bundleMax int64=512<<20
const bundleMaxFiles=4096
type EvidenceBundleFile struct{
 Name string `json:"name"`
 Size int64 `json:"size"`
 SHA256 string `json:"sha256"`
}
type EvidenceBundleManifest struct{
 Version int `json:"version"`
 CreatedAtMS int64 `json:"created_at_ms"`
 Files []EvidenceBundleFile `json:"files"`
 Consistency string `json:"consistency"`
}
type EvidenceBundleResult struct{
 SHA256 string `json:"sha256"`
 Manifest EvidenceBundleManifest `json:"manifest"`
}
func bundleSnapshot(ctx context.Context,source,target string)error{
 db,err:=sql.Open(driverName,snapshotDSN(source));if err!=nil{return err}
 _,err=db.ExecContext(ctx,"VACUUM INTO ?",target)
 return errors.Join(err,db.Close())
}
func bundleNameValid(name string)bool{
 if name=="recorder.sqlite"||name=="evidence/index.sqlite"{return true}
 if strings.HasSuffix(name,".pcapng"){return bundleNetworkName(name)}
 if !strings.HasPrefix(name,"evidence/")||!strings.HasSuffix(name,".mbraw"){return false}
 base:=strings.TrimPrefix(name,"evidence/")
 if len(base)!=42||filepath.Base(base)!=base{return false}
 for i,c:=range base[:36]{
  if i==8||i==13||i==18||i==23{if c!='-'{return false}}else if !((c>='0'&&c<='9')||(c>='a'&&c<='f')){return false}
 }
 return true
}
// The caller must stop recording for a joint recorder/evidence backup.
// The cooperative lock covers evidence writers; it does not lock unrelated
// legacy SQLite writers. This is not an atomic snapshot across databases.
func CreateEvidenceBundle(ctx context.Context,root,source,destination string)(EvidenceBundleResult,error){
 var out EvidenceBundleResult
 if err:=archiveNoDestination(destination);err!=nil{return out,err}
 if _,err:=os.Stat(root+".evidence/index.sqlite");err!=nil{return out,err}
 s,err:=openEVRStore(root);if err!=nil{return out,err};defer s.db.Close()
 // Recovery detects inconsistent indexed files and preserves original evidence.
 report,err:=s.recover(ctx);if err!=nil{return out,err}
 if report.Quarantined!=0||report.Partial!=0{return out,errors.New("resolve quarantined or partial evidence before verified bundle")}
 dir,err:=os.MkdirTemp(filepath.Dir(destination),".evidence-bundle-");if err!=nil{return out,err};defer os.RemoveAll(dir)
 if err:=os.Mkdir(filepath.Join(dir,"evidence"),0700);err!=nil{return out,err}
 m:=EvidenceBundleManifest{Version:1,CreatedAtMS:time.Now().UnixMilli(),Consistency:"offline caller; individually consistent SQLite snapshots; no cross-database atomicity"}
 var total int64
 add:=func(name,path string)error{
  if !bundleNameValid(name)||len(m.Files)>=bundleMaxFiles{return errors.New("invalid bundle entry or entry limit")}
  h,n,err:=archiveDigest(ctx,path,bundleMax-total);if err!=nil{return err}
  total+=n;m.Files=append(m.Files,EvidenceBundleFile{name,n,h});return nil
 }
 // Lock against cooperating EVR writers while copying the immutable segments.
 // Use a second connection to read the committed index for VACUUM INTO.
 err=s.locked(ctx,func(c *sql.Conn)error{
  var issues int
  if err:=c.QueryRowContext(ctx,"SELECT count(*) FROM evr_integrity_issues").Scan(&issues);err!=nil{return err}
  if issues!=0{return errors.New("evidence integrity issues require review")}
  if err:=bundleSnapshot(ctx,source,filepath.Join(dir,"recorder.sqlite"));err!=nil{return err}
  if err:=bundleSnapshot(ctx,filepath.Join(s.dir,"index.sqlite"),filepath.Join(dir,"evidence","index.sqlite"));err!=nil{return err}
  if _,err:=inspectArchiveDB(ctx,filepath.Join(dir,"recorder.sqlite"));err!=nil{return err}
  if err:=add("recorder.sqlite",filepath.Join(dir,"recorder.sqlite"));err!=nil{return err}
  if err:=add("evidence/index.sqlite",filepath.Join(dir,"evidence","index.sqlite"));err!=nil{return err}
  rows,err:=c.QueryContext(ctx,"SELECT name,sha256,size_bytes FROM evr_files WHERE status IN ('INDEXED','RECOVERED') UNION ALL SELECT name,sha256,size_bytes FROM network_files WHERE status='INDEXED' ORDER BY name");if err!=nil{return err};defer rows.Close()
  for rows.Next(){
   var name,hash string;var size int64
   if err:=rows.Scan(&name,&hash,&size);err!=nil{return err}
   entry:="evidence/"+name
   if !bundleNameValid(entry)||size<72||size>bundleMax-total{return errors.New("invalid segment name or size")}
   src:=filepath.Join(s.dir,name)
   info,err:=os.Lstat(src);if err!=nil{return err};if !info.Mode().IsRegular(){return errors.New("nonregular evidence segment")}
   f,err:=os.Open(src);if err!=nil{return err}
   dst,err:=os.OpenFile(filepath.Join(dir,entry),os.O_CREATE|os.O_EXCL|os.O_WRONLY,0600);if err!=nil{f.Close();return err}
   n,err:=io.Copy(dst,io.LimitReader(archiveContextReader{ctx,f},size+1))
   err=errors.Join(err,f.Close(),dst.Sync(),dst.Close());if err!=nil{return err}
   if n!=size{return errors.New("segment size changed")}
   if err:=add(entry,filepath.Join(dir,entry));err!=nil{return err}
   if m.Files[len(m.Files)-1].SHA256!=hash{return errors.New("segment hash changed")}
  }
  return rows.Err()
 })
 if err!=nil{return out,err}
 data,err:=json.Marshal(m);if err!=nil{return out,err}
 if len(data)>1<<20{return out,errors.New("bundle manifest too large")}
 staged:=filepath.Join(dir,"bundle.tar.gz")
 f,err:=os.OpenFile(staged,os.O_CREATE|os.O_EXCL|os.O_WRONLY,0600);if err!=nil{return out,err}
 gz:=gzip.NewWriter(f);tw:=tar.NewWriter(gz)
 write:=func(name string,size int64,r io.Reader)error{
  if err:=tw.WriteHeader(&tar.Header{Name:name,Mode:0600,Size:size,Typeflag:tar.TypeReg,Format:tar.FormatUSTAR});err!=nil{return err}
  n,err:=io.Copy(tw,archiveContextReader{ctx,r});if err!=nil{return err};if n!=size{return io.ErrUnexpectedEOF};return nil
 }
 err=write("manifest.json",int64(len(data)),strings.NewReader(string(data)))
 for _,e:=range m.Files{
  if err!=nil{break}
  in,x:=os.Open(filepath.Join(dir,e.Name));if x!=nil{err=x;break}
  err=errors.Join(write(e.Name,e.Size,in),in.Close())
 }
 err=errors.Join(err,tw.Close(),gz.Close(),f.Sync(),f.Close());if err!=nil{return out,err}
 hash,_,err:=archiveDigest(ctx,staged,bundleMax+(16<<20));if err!=nil{return out,err}
 if _,err:=VerifyEvidenceBundle(ctx,staged,hash);err!=nil{return out,err}
 if err:=os.Link(staged,destination);err!=nil{return out,err}
 return EvidenceBundleResult{hash,m},nil
}

// Verify checks outer trusted digest plus each ordered, regular entry.
// No extraction occurs; a matching checksum is not a digital signature.
func VerifyEvidenceBundle(ctx context.Context,path,expected string)(EvidenceBundleResult,error){
 return readEvidenceBundle(ctx,path,expected,"")
}
func readEvidenceBundle(ctx context.Context,path,expected,stage string)(EvidenceBundleResult,error){
 var out EvidenceBundleResult
 key,err:=normalizeArchiveSHA(expected);if err!=nil{return out,err}
 f,err:=os.Open(path);if err!=nil{return out,err};defer f.Close()
 h:=sha256.New();lr:=&io.LimitedReader{R:archiveContextReader{ctx,f},N:bundleMax+(16<<20)+1}
 gz,err:=gzip.NewReader(io.TeeReader(lr,h));if err!=nil{return out,err};defer gz.Close()
 tr:=tar.NewReader(gz)
 hd,err:=tr.Next();if err!=nil{return out,err}
 if hd.Name!="manifest.json"||hd.Typeflag!=tar.TypeReg||hd.Size<=0||hd.Size>1<<20||len(hd.PAXRecords)!=0{return out,errors.New("invalid bundle manifest entry")}
 data,err:=io.ReadAll(tr);if err!=nil{return out,err}
 var m EvidenceBundleManifest
 if err:=json.Unmarshal(data,&m);err!=nil{return out,err}
 if m.Version!=1||len(m.Files)<2||len(m.Files)>bundleMaxFiles{return out,errors.New("invalid bundle manifest")}
 seen:=map[string]bool{}
 var total int64
 for _,e:=range m.Files{
  if !bundleNameValid(e.Name)||seen[e.Name]||e.Size<=0||e.Size>bundleMax-total{return out,errors.New("invalid manifest file")}
  seen[e.Name]=true;total+=e.Size
  hd,err:=tr.Next();if err!=nil{return out,err}
  if hd.Name!=e.Name||hd.Typeflag!=tar.TypeReg||hd.Size!=e.Size||len(hd.PAXRecords)!=0{return out,errors.New("unexpected bundle entry")}
  digest:=sha256.New()
  var writer io.Writer=digest
  var dst *os.File
  if stage!=""{
   dst,err=os.OpenFile(filepath.Join(stage,e.Name),os.O_CREATE|os.O_EXCL|os.O_WRONLY,0600);if err!=nil{return out,err}
   writer=io.MultiWriter(digest,dst)
  }
  n,err:=io.Copy(writer,archiveContextReader{ctx,tr})
  if dst!=nil{err=errors.Join(err,dst.Sync(),dst.Close())}
  if err!=nil{return out,err}
  if n!=e.Size||hex.EncodeToString(digest.Sum(nil))!=e.SHA256{return out,fmt.Errorf("bundle entry checksum mismatch: %s",e.Name)}
 }
 if !seen["recorder.sqlite"]||!seen["evidence/index.sqlite"]{return out,errors.New("missing required databases")}
 if _,err:=tr.Next();err!=io.EOF{return out,errors.New("extra bundle entry")}
 // Drain gzip trailer (and reject extra uncompressed data). gzip's default
 // multistream mode also validates any following member, not just member one.
 var one [1]byte
 if n,err:=io.ReadFull(gz,one[:]);n!=0||err!=io.EOF{return out,errors.New("extra or corrupt gzip content")}
 if lr.N<=0||hex.EncodeToString(h.Sum(nil))!=key{return out,errors.New("bundle outer checksum mismatch")}
 return EvidenceBundleResult{key,m},nil
}

// RestoreEvidenceBundle extracts only manifest-listed files into a private
// sibling staging directory, then validates databases and all segment indexes.
// The destination must be new. Its data child is published by directory rename;
// an interrupted publication can leave an empty destination, never an old
// directory overwritten. The bundle layout is preserved for offline inspection.
func RestoreEvidenceBundle(ctx context.Context,path,expected,destination string)(EvidenceBundleResult,error){
 var out EvidenceBundleResult
 if err:=archiveNoDestination(destination);err!=nil{return out,err}
 stage,err:=os.MkdirTemp(filepath.Dir(destination),".bundle-restore-");if err!=nil{return out,err}
 defer os.RemoveAll(stage)
 if err:=os.Mkdir(filepath.Join(stage,"evidence"),0700);err!=nil{return out,err}
 out,err=readEvidenceBundle(ctx,path,expected,stage);if err!=nil{return out,err}
 if _,err:=inspectArchiveDB(ctx,filepath.Join(stage,"recorder.sqlite"));err!=nil{return out,err}
 // Open the staged index directly; do not run schema creation on the archive.
 dir:=filepath.Join(stage,"evidence")
 db,err:=sql.Open(driverName,fileURI(filepath.Join(dir,"index.sqlite"))+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=synchronous(FULL)")
 if err!=nil{return out,err}
 db.SetMaxOpenConns(1)
 store:=&evrStore{db:db,dir:dir}
 // Legacy bundles before network support may omit the network tables.
 if _,err:=db.Exec(networkIndexSchema+faultWindowSchema+autoFaultSchema+evidenceSealSchema);err!=nil{db.Close();return out,err}
 report,err:=store.recover(ctx)
 if err!=nil{db.Close();return out,err}
 var issues int
 err=db.QueryRowContext(ctx,"SELECT count(*) FROM evr_integrity_issues").Scan(&issues)
 err=errors.Join(err,db.Close());if err!=nil{return out,err}
 if issues!=0||report.Recovered!=0||report.Partial!=0||report.Quarantined!=0{return out,errors.New("restored evidence does not match committed index")}
 // Reconciliation runs only on staging. Old bundles may receive empty
 // NETWORK tables, so the restored index need not be byte-identical.
 if err:=archiveSync(filepath.Join(dir,"index.sqlite"));err!=nil{return out,err}
 if err:=syncEvidenceDir(dir);err!=nil{return out,err}
 if err:=syncEvidenceDir(stage);err!=nil{return out,err}
 if err:=ctx.Err();err!=nil{return out,err}
 if err:=os.Mkdir(destination,0700);err!=nil{return out,err}
 if err:=os.Rename(stage,filepath.Join(destination,"data"));err!=nil{_ = os.Remove(destination);return out,err}
 if err:=syncEvidenceDir(destination);err!=nil{return out,err}
 if err:=syncEvidenceDir(filepath.Dir(destination));err!=nil{return out,err}
 return out,nil
}
