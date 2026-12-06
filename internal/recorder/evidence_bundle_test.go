package recorder

import (
 "context"
 "os"
 "path/filepath"
 "testing"
 "time"
 "modbus-ai-studio/internal/modbus"
)
func TestEvidenceBundleIncludesIndexAndSegments(t *testing.T){
 t.Setenv("MODBUS_LIVE_EVR","1")
 ctx,cancel:=context.WithTimeout(context.Background(),30*time.Second);defer cancel()
 dir:=t.TempDir();root:=filepath.Join(dir,"packets.sqlite3")
 r,err:=Open(root);if err!=nil{t.Fatal(err)}
 sid,err:=r.StartSession(modbus.ModeTCP,"sim",1);if err!=nil{t.Fatal(err)}
 if err:=r.Record(sid,modbus.Packet{Time:time.Now(),Mode:modbus.ModeTCP,Dir:modbus.DirRX,Status:modbus.StatusSuccess,Raw:[]byte{1,2,3}});err!=nil{t.Fatal(err)}
 if err:=r.Close();err!=nil{t.Fatal(err)}
 dest:=filepath.Join(dir,"bundle.tar.gz")
 b,err:=CreateEvidenceBundle(ctx,root,root,dest);if err!=nil{t.Fatal(err)}
 if len(b.Manifest.Files)!=3{t.Fatalf("bundle files %+v",b.Manifest.Files)}
 if _,err:=VerifyEvidenceBundle(ctx,dest,b.SHA256);err!=nil{t.Fatal(err)}
 if _,err:=CreateEvidenceBundle(ctx,root,root,dest);err==nil{t.Fatal("overwrote bundle")}
 data,err:=os.ReadFile(dest);if err!=nil{t.Fatal(err)}
 data[len(data)/2]^=1
 bad:=filepath.Join(dir,"bad.tar.gz");if err:=os.WriteFile(bad,data,0600);err!=nil{t.Fatal(err)}
 if _,err:=VerifyEvidenceBundle(ctx,bad,b.SHA256);err==nil{t.Fatal("accepted tampered bundle")}
 if _,err:=os.Stat(root);err!=nil{t.Fatal(err)}
}
