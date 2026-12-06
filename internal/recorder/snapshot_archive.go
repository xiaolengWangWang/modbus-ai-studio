package recorder

import (
 "archive/tar"
 "bufio"
 "compress/gzip"
 "context"
 "crypto/rand"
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

// Snapshot archives contain the complete current SQLite file, including inline
// capture blocks. They are not sealed v1.6 external-segment volumes.
const archiveMaxDB int64 = 256 << 20
const archiveMaxCompressed int64 = archiveMaxDB + (8 << 20)
const archiveMaxManifest int64 = 64 << 10

type ArchiveManifest struct {
 Version int `json:"manifest_version"`
 Product string `json:"product_id"`
 ArchiveID string `json:"archive_uid"`
 CreatedAt int64 `json:"created_at_ms"`
 Database string `json:"database"`
 Size int64 `json:"database_size_bytes"`
 SHA256 string `json:"database_sha256"`
 Counts map[string]int64 `json:"row_counts"`
}
type ArchiveResult struct {
 Manifest ArchiveManifest `json:"manifest"`
 SHA256 string `json:"archive_sha256"`
}
type archiveContextReader struct {ctx context.Context; r io.Reader}
func (r archiveContextReader) Read(p []byte)(int,error){
 if err:=r.ctx.Err();err!=nil{return 0,err}
 return r.r.Read(p)
}
func archiveDigest(ctx context.Context,path string,limit int64)(string,int64,error){
 f,err:=os.Open(path);if err!=nil{return "",0,err};defer f.Close()
 h:=sha256.New()
 n,err:=io.Copy(h,io.LimitReader(archiveContextReader{ctx,f},limit+1))
 if err!=nil{return "",0,err};if n>limit{return "",0,errors.New("archive size limit exceeded")}
 return hex.EncodeToString(h.Sum(nil)),n,nil
}
func inspectArchiveDB(ctx context.Context,path string)(map[string]int64,error){
 db,err:=readDatabase(path);if err!=nil{return nil,err};defer db.Close()
 var check string
 if err:=db.QueryRowContext(ctx,"PRAGMA integrity_check").Scan(&check);err!=nil{return nil,err}
 if check!="ok"{return nil,fmt.Errorf("integrity_check: %s",check)}
 var bad int
 if err:=db.QueryRowContext(ctx,"SELECT count(*) FROM pragma_foreign_key_check").Scan(&bad);err!=nil{return nil,err}
 if bad!=0{return nil,errors.New("foreign_key_check failed")}
 counts:=map[string]int64{}
 for _,table:=range []string{"sessions","events","packets","control_packets","anomalies","capture_blocks","control_exchanges","live_events","live_event_payloads","event_payloads","legacy_event_evidence","schema_migrations"}{
  var exists int
  if err:=db.QueryRowContext(ctx,"SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?",table).Scan(&exists);err!=nil{return nil,err}
  if exists==0{continue}
  var n int64
  if err:=db.QueryRowContext(ctx,"SELECT count(*) FROM "+table).Scan(&n);err!=nil{return nil,err}
  counts[table]=n
 }
 if _,ok:=counts["sessions"];!ok{return nil,errors.New("missing sessions")}
 if _,ok:=counts["events"];!ok{return nil,errors.New("missing events")}
 return counts,nil
}
func archiveNoDestination(path string)error{
 if _,err:=os.Lstat(path);err==nil{return errors.New("destination already exists")}else if !os.IsNotExist(err){return err}
 return nil
}
func archiveSync(path string)error{
 f,err:=os.OpenFile(path,os.O_RDWR,0);if err!=nil{return err}
 return errors.Join(f.Sync(),f.Close())
}
func archiveChecksums(manifest []byte,dbHash string)[]byte{
 return []byte(fmt.Sprintf("%x  manifest.json\n%s  index.sqlite\n",sha256.Sum256(manifest),dbHash))
}

// CreateSnapshotArchive uses VACUUM INTO, not a copy of the live main file.
// This deliberately does not seal, delete or mark an active source as archived.
func CreateSnapshotArchive(ctx context.Context,source,destination string)(ArchiveResult,error){
 var result ArchiveResult
 if err:=archiveNoDestination(destination);err!=nil{return result,err}
 dir,err:=os.MkdirTemp(filepath.Dir(destination),".archive-build-");if err!=nil{return result,err};defer os.RemoveAll(dir)
 snapshot:=filepath.Join(dir,"index.sqlite")
 db,err:=sql.Open(driverName,snapshotDSN(source));if err!=nil{return result,err}
 db.SetMaxOpenConns(1)
 _,err=db.ExecContext(ctx,"VACUUM INTO ?",snapshot)
 err=errors.Join(err,db.Close());if err!=nil{return result,err}
 hash,size,err:=archiveDigest(ctx,snapshot,archiveMaxDB);if err!=nil{return result,err}
 counts,err:=inspectArchiveDB(ctx,snapshot);if err!=nil{return result,err}
 m:=ArchiveManifest{Version:1,Product:"modbus",ArchiveID:rand.Text(),CreatedAt:time.Now().UnixMilli(),Database:"index.sqlite",Size:size,SHA256:hash,Counts:counts}
 manifest,err:=json.MarshalIndent(m,"","  ");if err!=nil{return result,err}
 staged:=filepath.Join(dir,"archive.tar.gz")
 out,err:=os.OpenFile(staged,os.O_CREATE|os.O_EXCL|os.O_WRONLY,0600);if err!=nil{return result,err}
 gz:=gzip.NewWriter(out);tw:=tar.NewWriter(gz)
 write:=func(name string,size int64,r io.Reader)error{
  if err:=tw.WriteHeader(&tar.Header{Name:name,Mode:0600,Size:size,Typeflag:tar.TypeReg,Format:tar.FormatUSTAR});err!=nil{return err}
  n,err:=io.Copy(tw,archiveContextReader{ctx,r});if err!=nil{return err};if n!=size{return io.ErrUnexpectedEOF};return nil
 }
 err=write("manifest.json",int64(len(manifest)),strings.NewReader(string(manifest)))
 checks:=archiveChecksums(manifest,hash)
 if err==nil{err=write("checksums.sha256",int64(len(checks)),strings.NewReader(string(checks)))}
 if err==nil{
  f,e:=os.Open(snapshot)
  if e!=nil{err=e}else{err=errors.Join(write("index.sqlite",size,f),f.Close())}
 }
 err=errors.Join(err,tw.Close(),gz.Close(),out.Sync(),out.Close());if err!=nil{return result,err}
 outer,_,err:=archiveDigest(ctx,staged,archiveMaxCompressed);if err!=nil{return result,err}
 verified:=filepath.Join(dir,"verified.sqlite")
 got,err:=RestoreSnapshotArchive(ctx,staged,outer,verified);if err!=nil{return result,err}
 if got.Manifest.SHA256!=hash{return result,errors.New("verification mismatch")}
 if err:=os.Link(staged,destination);err!=nil{return result,err}
 return got,nil
}

// RestoreSnapshotArchive accepts only the three fixed regular files, validates
// the independently supplied archive SHA-256 and publishes a new file only.
func RestoreSnapshotArchive(ctx context.Context,archive,expectedSHA,destination string)(ArchiveResult,error){
 var result ArchiveResult
 decoded,err:=hex.DecodeString(expectedSHA);if err!=nil||len(decoded)!=sha256.Size{return result,errors.New("expected archive SHA-256 is required")}
 if err:=archiveNoDestination(destination);err!=nil{return result,err}
 dir,err:=os.MkdirTemp(filepath.Dir(destination),".archive-restore-");if err!=nil{return result,err};defer os.RemoveAll(dir)
 f,err:=os.Open(archive);if err!=nil{return result,err};defer f.Close()
 // Copy and hash exactly the bytes that will be parsed, avoiding a second
 // open of a mutable input. Bounded staging also rejects oversized archives.
 staged:=filepath.Join(dir,"input.tar.gz")
 copyFile,err:=os.OpenFile(staged,os.O_CREATE|os.O_EXCL|os.O_WRONLY,0600);if err!=nil{return result,err}
 h:=sha256.New()
 n,err:=io.Copy(io.MultiWriter(copyFile,h),io.LimitReader(archiveContextReader{ctx,f},archiveMaxCompressed+1))
 err=errors.Join(err,copyFile.Close());if err!=nil{return result,err}
 if n>archiveMaxCompressed||!strings.EqualFold(hex.EncodeToString(h.Sum(nil)),expectedSHA){return result,errors.New("archive size or SHA-256 mismatch")}
 in,err:=os.Open(staged);if err!=nil{return result,err};defer in.Close()
 buffered:=bufio.NewReader(in)
 gz,err:=gzip.NewReader(buffered);if err!=nil{return result,err};defer gz.Close();gz.Multistream(false)
 tr:=tar.NewReader(io.LimitReader(archiveContextReader{ctx,gz},archiveMaxDB+archiveMaxManifest+65536))
 entry:=func(name string,limit int64)(int64,error){
  hd,err:=tr.Next();if err!=nil{return 0,err}
  if hd.Name!=name||hd.Typeflag!=tar.TypeReg||hd.Size<0||hd.Size>limit||len(hd.PAXRecords)!=0{return 0,fmt.Errorf("invalid archive entry: %q",hd.Name)}
  return hd.Size,nil
 }
 size,err:=entry("manifest.json",archiveMaxManifest);if err!=nil{return result,err}
 manifest,err:=io.ReadAll(tr);if err!=nil||int64(len(manifest))!=size{return result,errors.New("invalid manifest bytes")}
 var m ArchiveManifest
 if err:=json.Unmarshal(manifest,&m);err!=nil{return result,err}
 if m.Version!=1||m.Product!="modbus"||m.Database!="index.sqlite"||m.Size<=0||m.Size>archiveMaxDB{return result,errors.New("invalid archive manifest")}
 dbhash,err:=hex.DecodeString(m.SHA256);if err!=nil||len(dbhash)!=sha256.Size{return result,errors.New("invalid database hash")}
 if _,err:=entry("checksums.sha256",1024);err!=nil{return result,err}
 checks,err:=io.ReadAll(tr);if err!=nil{return result,err}
 if string(checks)!=string(archiveChecksums(manifest,m.SHA256)){return result,errors.New("manifest checksum mismatch")}
 size,err=entry("index.sqlite",archiveMaxDB);if err!=nil{return result,err};if size!=m.Size{return result,errors.New("database size mismatch")}
 path:=filepath.Join(dir,"index.sqlite")
 dst,err:=os.OpenFile(path,os.O_CREATE|os.O_EXCL|os.O_WRONLY,0600);if err!=nil{return result,err}
 h.Reset();n,err=io.Copy(io.MultiWriter(dst,h),tr);err=errors.Join(err,dst.Sync(),dst.Close())
 if err!=nil{return result,err}
 if n!=size||hex.EncodeToString(h.Sum(nil))!=m.SHA256{return result,errors.New("database checksum mismatch")}
 if _,err:=tr.Next();err!=io.EOF{return result,errors.New("unexpected additional archive entry")}
 // Consume the gzip trailer and reject additional decompressed/encoded bytes.
 var one [1]byte
 if n,err:=io.ReadFull(gz,one[:]);n!=0||err!=io.EOF{return result,errors.New("invalid gzip trailer or trailing content")}
 if _,err:=buffered.Peek(1);err!=io.EOF{return result,errors.New("unexpected trailing gzip stream")}
 counts,err:=inspectArchiveDB(ctx,path);if err!=nil{return result,err}
 if len(counts)!=len(m.Counts){return result,errors.New("archive row counts mismatch")}
 for k,v:=range counts{if expected,ok:=m.Counts[k];!ok||expected!=v{return result,fmt.Errorf("archive row count mismatch: %s",k)}}
 if err:=archiveSync(path);err!=nil{return result,err}
 if err:=os.Link(path,destination);err!=nil{return result,err}
 return ArchiveResult{Manifest:m,SHA256:strings.ToLower(expectedSHA)},nil
}

func normalizeArchiveSHA(s string)(string,error){
 decoded,err:=hex.DecodeString(s)
 if err!=nil||len(decoded)!=sha256.Size{return "",errors.New("expected archive SHA-256 is required")}
 return strings.ToLower(s),nil
}
