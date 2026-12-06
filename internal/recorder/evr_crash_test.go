package recorder

import (
 "context"
 "database/sql"
 "os"
 "os/exec"
 "path/filepath"
 "testing"
 "time"
)

// Subprocess exits without Go cleanup at selected file/index boundaries.
// These are process-crash tests, not physical power-loss tests.
func TestEVRCrashChild(t *testing.T){
 mode:=os.Getenv("MODBUS_EVR_CRASH_CHILD")
 if mode==""{return}
 root:=os.Getenv("MODBUS_EVR_CRASH_ROOT")
 s,err:=openEVRStore(root);if err!=nil{t.Fatal(err)}
 file,batch,capture:=newEvidenceUID(),newEvidenceUID(),newEvidenceUID()
 path:=filepath.Join(s.dir,file.String()+".mbraw")
 f,err:=os.OpenFile(path,os.O_CREATE|os.O_EXCL|os.O_WRONLY,0600);if err!=nil{t.Fatal(err)}
 if err:=writeEvidenceBytes(f,evrHeader(s.volume,file,123));err!=nil{t.Fatal(err)}
 if mode=="header"||mode=="payload"{
  var raw=[4]byte{1,2,3,4}
  // Construct a complete record in memory, then write only its prefix.
  var b byteBuffer
  if err:=evrWriteBatchRecord(&b,batch,capture,1,456,2,0,1,raw[:]);err!=nil{t.Fatal(err)}
  end:=88;if mode=="payload"{end=90}
  if err:=writeEvidenceBytes(f,b.data[:end]);err!=nil{t.Fatal(err)}
  if err:=f.Sync();err!=nil{t.Fatal(err)}
  os.Exit(73)
 }
 if err:=evrWriteBatchRecord(f,batch,capture,1,456,2,0,1,[]byte{1,2,3});err!=nil{t.Fatal(err)}
 if mode=="before-sync"{os.Exit(73)}
 if err:=f.Sync();err!=nil{t.Fatal(err)}
 if err:=f.Close();err!=nil{t.Fatal(err)}
 if mode=="after-sync"{os.Exit(73)}
 rows,result,err:=readEVRRows(context.Background(),path);if err!=nil{t.Fatal(err)}
 if mode=="before-commit"{
  c,err:=s.db.Conn(context.Background());if err!=nil{t.Fatal(err)}
  if _,err:=c.ExecContext(context.Background(),"BEGIN IMMEDIATE");err!=nil{t.Fatal(err)}
  if err:=s.indexRows(context.Background(),c,filepath.Base(path),rows,result,"INDEXED",nil);err!=nil{t.Fatal(err)}
  os.Exit(73)
 }
 if mode=="after-commit"{
  if err:=s.locked(context.Background(),func(c *sql.Conn)error{return s.indexRows(context.Background(),c,filepath.Base(path),rows,result,"INDEXED",nil)});err!=nil{t.Fatal(err)}
  os.Exit(73)
 }
 t.Fatal("unknown crash mode")
}
type byteBuffer struct{data []byte}
func (b *byteBuffer) Write(p []byte)(int,error){b.data=append(b.data,p...);return len(p),nil}
func TestEVRSubprocessCrashRecovery(t *testing.T){
 for _,mode:=range []string{"header","payload","before-sync","after-sync","before-commit","after-commit"}{
  t.Run(mode,func(t *testing.T){
   root:=filepath.Join(t.TempDir(),"packets.sqlite3")
   ctx,cancel:=context.WithTimeout(context.Background(),30*time.Second);defer cancel()
   cmd:=exec.CommandContext(ctx,os.Args[0],"-test.run=^TestEVRCrashChild$")
   cmd.Env=append(os.Environ(),"MODBUS_EVR_CRASH_CHILD="+mode,"MODBUS_EVR_CRASH_ROOT="+root)
   output,err:=cmd.CombinedOutput()
   e,ok:=err.(*exec.ExitError);if !ok||e.ExitCode()!=73{t.Fatalf("child exit %v: %s",err,output)}
   paths,err:=filepath.Glob(root+".evidence/*.mbraw");if err!=nil||len(paths)!=1{t.Fatalf("segments %v %v",paths,err)}
   original,err:=os.ReadFile(paths[0]);if err!=nil{t.Fatal(err)}
   report,err:=RecoverEVREvidence(ctx,root);if err!=nil{t.Fatal(err)}
   s,err:=openEVRStore(root);if err!=nil{t.Fatal(err)};defer s.db.Close()
   var n int
   if err:=s.db.QueryRow("SELECT count(*) FROM evr_records").Scan(&n);err!=nil{t.Fatal(err)}
   switch mode{
   case "header","payload":
    if n!=0||report.Quarantined!=1{t.Fatalf("bad tail indexed: %+v %d",report,n)}
   case "before-sync":
    // A process exit may retain dirty cache data; recovery must sync actual bytes.
    if n!=1||report.Recovered!=1{t.Fatalf("unexpected process exit recovery %+v %d",report,n)}
   case "after-sync","before-commit":
    if n!=1||report.Recovered!=1{t.Fatalf("missing orphan %+v %d",report,n)}
   case "after-commit":
    if n!=1||report.Indexed!=1{t.Fatalf("committed evidence not recognized %+v %d",report,n)}
   }
   if _,err:=s.recover(ctx);err!=nil{t.Fatal(err)}
   var repeated int
   if err:=s.db.QueryRow("SELECT count(*) FROM evr_records").Scan(&repeated);err!=nil||repeated!=n{t.Fatalf("duplicate %d %v",repeated,err)}
   after,err:=os.ReadFile(paths[0]);if err!=nil||string(original)!=string(after){t.Fatal("recovery changed original bytes")}
  })
 }
}
