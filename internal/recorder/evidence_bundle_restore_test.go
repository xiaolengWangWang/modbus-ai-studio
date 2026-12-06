package recorder

import (
 "context"
 "os"
 "path/filepath"
 "testing"
 "time"
 "modbus-ai-studio/internal/modbus"
 "modbus-ai-studio/internal/transport"
)
func TestEvidenceBundleRestoreNetworkAndEVR(t *testing.T){
 t.Setenv("MODBUS_LIVE_EVR","1")
 ctx,cancel:=context.WithTimeout(context.Background(),30*time.Second);defer cancel()
 dir:=t.TempDir();root:=filepath.Join(dir,"packets.sqlite3")
 r,err:=Open(root);if err!=nil{t.Fatal(err)}
 id,err:=r.StartSession(modbus.ModeTCP,"sim",1);if err!=nil{t.Fatal(err)}
 if err:=r.Record(id,modbus.Packet{Time:time.Now(),Mode:modbus.ModeTCP,Dir:modbus.DirRX,Status:modbus.StatusSuccess,Raw:[]byte{1,2,3}});err!=nil{t.Fatal(err)}
 if err:=r.Capture(id,"fixture",transport.CaptureRecord{Layer:"NETWORK",Time:time.Now(),LinkType:1,OriginalLength:5,Raw:[]byte{4,5,6}});err!=nil{t.Fatal(err)}
 if err:=r.Close();err!=nil{t.Fatal(err)}
 path:=filepath.Join(dir,"bundle.tar.gz")
 b,err:=CreateEvidenceBundle(ctx,root,root,path);if err!=nil{t.Fatal(err)}
 if len(b.Manifest.Files)!=4{t.Fatalf("bundle files %+v",b.Manifest.Files)}
 dst:=filepath.Join(dir,"restored")
 if _,err:=RestoreEvidenceBundle(ctx,path,b.SHA256,dst);err!=nil{t.Fatal(err)}
 db,err:=readDatabase(filepath.Join(dst,"data","evidence","index.sqlite"));if err!=nil{t.Fatal(err)};defer db.Close()
 for _,table:=range []string{"evr_records","network_packets"}{
  var n int
  if err:=db.QueryRow("SELECT count(*) FROM "+table).Scan(&n);err!=nil||n!=1{t.Fatalf("%s %d %v",table,n,err)}
 }
 if _,err:=RestoreEvidenceBundle(ctx,path,b.SHA256,dst);err==nil{t.Fatal("overwrote restored directory")}
 bad:=filepath.Join(dir,"bad")
 if _,err:=RestoreEvidenceBundle(ctx,path,"0000000000000000000000000000000000000000000000000000000000000000",bad);err==nil{t.Fatal("accepted bad digest")}
 if _,err:=os.Stat(bad);!os.IsNotExist(err){t.Fatal("failed restore published")}
}
