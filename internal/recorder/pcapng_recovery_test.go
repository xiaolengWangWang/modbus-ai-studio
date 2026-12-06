package recorder

import (
 "bytes"
 "context"
 "os"
 "path/filepath"
 "testing"
 "time"
 "modbus-ai-studio/internal/transport"
)
func TestPCAPNGRecoverValidPrefixAndTamper(t *testing.T){
 ctx:=context.Background();dir:=t.TempDir()
 var b bytes.Buffer;p:=pcapngWriter{w:&b}
 if err:=p.start();err!=nil{t.Fatal(err)}
 for i:=0;i<2;i++{if err:=p.record(transport.CaptureRecord{Layer:"NETWORK",LinkType:1,Time:time.Unix(1,int64(i)),OriginalLength:5,Raw:[]byte{1,2,byte(i)}});err!=nil{t.Fatal(err)}}
 path:=filepath.Join(dir,"network.pcapng")
 raw:=b.Bytes()
 if err:=os.WriteFile(path,raw,0600);err!=nil{t.Fatal(err)}
 result,err:=ScanPCAPNG(ctx,path,func(p PCAPNGIndex)error{
  if !bytes.Equal(raw[p.PayloadOffset:p.PayloadOffset+int64(p.CapturedLen)],[]byte{1,2,byte(p.Seq-1)})||p.TimestampNS!=1000000000+uint64(p.Seq-1){t.Fatalf("index %+v",p)}
  return nil
 })
 if err!=nil||result.Packets!=2{t.Fatalf("%+v %v",result,err)}
 truncated:=bytes.Clone(raw[:len(raw)-1])
 if err:=os.WriteFile(path,truncated,0600);err!=nil{t.Fatal(err)}
 dest:=filepath.Join(dir,"partial.sqlite")
 result,err=RecoverPCAPNGIndex(ctx,path,dest);if err!=nil||result.Packets!=1||result.Issue!="TRUNCATED_BLOCK"{t.Fatalf("%+v %v",result,err)}
 db,err:=readDatabase(dest);if err!=nil{t.Fatal(err)};defer db.Close()
 var state string
 if err:=db.QueryRow("SELECT status FROM pcapng_source").Scan(&state);err!=nil||state!="PARTIAL"{t.Fatalf("status %s %v",state,err)}
 got,err:=os.ReadFile(path);if err!=nil||!bytes.Equal(got,truncated){t.Fatal("source modified")}
 if _,err:=RecoverPCAPNGIndex(ctx,path,dest);err==nil{t.Fatal("overwrite accepted")}
}
