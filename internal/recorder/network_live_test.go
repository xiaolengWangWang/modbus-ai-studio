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
func TestLiveNetworkExternalIndex(t *testing.T){
 t.Setenv("MODBUS_LIVE_EVR","1")
 root:=filepath.Join(t.TempDir(),"packets.sqlite3")
 r,err:=Open(root);if err!=nil{t.Fatal(err)}
 sid,err:=r.StartSession(modbus.ModeTCP,"sim",1);if err!=nil{t.Fatal(err)}
 if err:=r.Capture(sid,"fixture",transport.CaptureRecord{Layer:"NETWORK",Time:time.Now(),LinkType:1,OriginalLength:5,Raw:[]byte{1,2,3}});err!=nil{t.Fatal(err)}
 if err:=r.Close();err!=nil{t.Fatal(err)}
 s,err:=openEVRStore(root);if err!=nil{t.Fatal(err)};defer s.db.Close()
 var name string;var off int64;var n int
 if err:=s.db.QueryRow("SELECT name,payload_offset,captured_len FROM network_packets WHERE session_id=?",sid).Scan(&name,&off,&n);err!=nil{t.Fatal(err)}
 data,err:=os.ReadFile(filepath.Join(s.dir,name));if err!=nil{t.Fatal(err)}
 if n!=3||string(data[off:off+int64(n)])!="\x01\x02\x03"{t.Fatal("wrong network payload")}
 if _,err:=s.recover(context.Background());err!=nil{t.Fatal(err)}
 if err:=os.Remove(filepath.Join(s.dir,name));err!=nil{t.Fatal(err)}
 if _,err:=s.recover(context.Background());err!=nil{t.Fatal(err)}
 var status string
 if err:=s.db.QueryRow("SELECT status FROM network_files").Scan(&status);err!=nil||status!="QUARANTINED"{t.Fatalf("status %s %v",status,err)}
}
