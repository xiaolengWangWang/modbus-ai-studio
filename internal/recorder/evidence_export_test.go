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
func TestEVR1OffsetsCRCAndTruncatedTail(t *testing.T){
 var b bytes.Buffer
 volume,file,capture:=newEvidenceUID(),newEvidenceUID(),newEvidenceUID()
 raw:=[]byte{0,1,2,255}
 b.Write(evrHeader(volume,file,123))
 if err:=evrWriteRecord(&b,newEvidenceUID(),capture,1,456,2,raw);err!=nil{t.Fatal(err)}
 path:=filepath.Join(t.TempDir(),"test.mbraw")
 if err:=os.WriteFile(path,b.Bytes(),0600);err!=nil{t.Fatal(err)}
 result,err:=ScanEVR1(context.Background(),path,func(x EVRIndex)error{
  if x.RecordOffset!=72||x.FileOffset!=160||x.RecordLen!=104||x.CaptureUID!=capture.String()||x.CapturedAtNS!=456{t.Fatalf("index %+v",x)}
  return nil
 })
 if err!=nil||result.Records!=1||result.ValidEnd!=176{t.Fatalf("scan %+v %v",result,err)}
 bad:=bytes.Clone(b.Bytes());bad[160]^=1
 if err:=os.WriteFile(path,bad,0600);err!=nil{t.Fatal(err)}
 result,err=ScanEVR1(context.Background(),path,nil);if err==nil||result.Issue!="PAYLOAD_CRC_MISMATCH"{t.Fatalf("tamper %+v %v",result,err)}
 short:=b.Bytes()[:len(b.Bytes())-2]
 if err:=os.WriteFile(path,short,0600);err!=nil{t.Fatal(err)}
 result,err=ScanEVR1(context.Background(),path,nil);if err==nil||result.ValidEnd!=72{t.Fatalf("tail %+v %v",result,err)}
 got,err:=os.ReadFile(path);if err!=nil||!bytes.Equal(got,short){t.Fatal("scanner modified evidence")}
}
func TestPCAPNGNetworkOnlyBlockLengths(t *testing.T){
 var b bytes.Buffer;p:=pcapngWriter{w:&b}
 if err:=p.start();err!=nil{t.Fatal(err)}
 for _,r:=range []transport.CaptureRecord{{Layer:"APP",Raw:[]byte{9,9}},{Layer:"STATUS"},{Layer:"NETWORK",Time:time.Unix(1,2),LinkType:1,OriginalLength:7,Raw:[]byte{1,2,3}}}{
  if err:=p.record(r);err!=nil{t.Fatal(err)}
 }
 if p.result.Packets!=1||p.result.TruncatedPackets!=1||p.result.ApplicationObservations!=1||p.result.StatusObservations!=1{t.Fatalf("counts %+v",p.result)}
 data:=b.Bytes();kinds:=[]uint32{0x0a0d0d0a,1,6}
 for _,kind:=range kinds{
  if len(data)<12||evrLE.Uint32(data)!=kind{t.Fatal("invalid block")}
  n:=int(evrLE.Uint32(data[4:]));if n<12||n>len(data)||n%4!=0||evrLE.Uint32(data[n-4:])!=uint32(n){t.Fatal("block length")}
  if kind==6&&(evrLE.Uint32(data[20:])!=3||evrLE.Uint32(data[24:])!=7||!bytes.Equal(data[28:31],[]byte{1,2,3})){t.Fatal("packet bytes")}
  data=data[n:]
 }
 if len(data)!=0{t.Fatal("trailing bytes")}
}
