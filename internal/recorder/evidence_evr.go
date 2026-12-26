package recorder

import (
 "bufio"
 "context"
 "crypto/rand"
 "crypto/sha256"
 "encoding/binary"
 "encoding/hex"
 "errors"
 "fmt"
 "hash/crc32"
 "io"
 "os"
 "path/filepath"
 "time"

	"github.com/google/uuid"

	"modbus-ai-studio/internal/modbus"
)

const evrMaxPayload=64<<20
const evrMaxFile=256<<20
var evrCRC=crc32.MakeTable(crc32.Castagnoli)
var evrLE=binary.LittleEndian

type EvidenceUID [16]byte
func (u EvidenceUID) String()string{
 var b [36]byte
 hex.Encode(b[:8],u[:4]);b[8]='-'
 hex.Encode(b[9:13],u[4:6]);b[13]='-'
 hex.Encode(b[14:18],u[6:8]);b[18]='-'
 hex.Encode(b[19:23],u[8:10]);b[23]='-'
 hex.Encode(b[24:],u[10:]);return string(b[:])
}
func newEvidenceUID() EvidenceUID{
 var u EvidenceUID
 rand.Read(u[:]);u[6]=u[6]&15|64;u[8]=u[8]&63|128
 return u
}
// newDecodedEvidenceUID uses time-ordered keys for SQLite index locality.
// The ID reflects generation time, while the packet carries its own capture time.
func newDecodedEvidenceUID() EvidenceUID {
 u, err := uuid.NewV7()
 if err != nil {
  return newEvidenceUID()
 }
 return EvidenceUID(u)
}
func legacyEvidenceUID(s string)EvidenceUID{
 h:=sha256.Sum256([]byte(s));var u EvidenceUID;copy(u[:],h[:16])
 // Deterministic custom UUID v8 for historical export, not a capture-time UID.
 u[6]=u[6]&15|128;u[8]=u[8]&63|128
 return u
}
type EVRIndex struct {
 VolumeUID string `json:"volume_uid"`
 FileUID string `json:"file_uid"`
 CaptureUID string `json:"capture_uid"`
 BatchUID string `json:"batch_uid"`
 Seq uint64 `json:"record_seq"`
 RecordOffset int64 `json:"record_offset"`
 FileOffset int64 `json:"file_offset"`
 RecordLen int64 `json:"record_len"`
 RawLen int64 `json:"raw_len"`
 CapturedAtNS int64 `json:"captured_at_ns"`
 Direction byte `json:"direction"`
 CRC uint32 `json:"payload_crc32c"`
 SHA256 string `json:"sha256"`
 BatchSHA256 string `json:"batch_sha256"`
 BatchIndex uint32 `json:"batch_record_index"`
 BatchCount uint32 `json:"batch_record_count"`
}
type EVRScanResult struct {
 Records uint64 `json:"records"`
 ValidEnd int64 `json:"valid_end"`
 Issue string `json:"issue,omitempty"`
 MissingRecords uint32 `json:"missing_records,omitempty"`
}
func writeEvidenceBytes(w io.Writer,p []byte)error{
 n,err:=w.Write(p);if err==nil&&n!=len(p){err=io.ErrShortWrite};return err
}
func evrHeader(volume,file EvidenceUID,created int64)[]byte{
 h:=make([]byte,72);copy(h,[]byte("MBRAW\x00\x00\x00"))
 evrLE.PutUint16(h[8:],1);evrLE.PutUint16(h[10:],72);evrLE.PutUint64(h[12:],1)
 copy(h[20:36],volume[:]);copy(h[36:52],file[:]);evrLE.PutUint64(h[52:],uint64(created))
 evrLE.PutUint32(h[68:],crc32.Checksum(h[:68],evrCRC));return h
}
// Historical export deliberately uses one record per batch. This is valid EVR1
// but is not the optimized live writer or proof of capture-boundary identity.
func evrWriteRecord(w io.Writer,batch,capture EvidenceUID,seq uint64,ns int64,direction byte,raw []byte)error{
 return evrWriteBatchRecord(w,batch,capture,seq,ns,direction,0,1,raw)
}
func evrWriteBatchRecord(w io.Writer,batch,capture EvidenceUID,seq uint64,ns int64,direction byte,index,count uint32,raw []byte)error{
 if len(raw)>evrMaxPayload||direction<1||direction>3||seq==0||count==0||count>500||index>=count{return errors.New("invalid EVR record")}
 h:=make([]byte,88);copy(h,"EVR1");evrLE.PutUint16(h[4:],1);evrLE.PutUint16(h[6:],88)
 copy(h[8:24],batch[:]);copy(h[24:40],capture[:]);evrLE.PutUint64(h[40:],seq)
 evrLE.PutUint32(h[48:],index);evrLE.PutUint32(h[52:],count);evrLE.PutUint64(h[56:],uint64(ns));h[64]=direction
 evrLE.PutUint64(h[72:],uint64(len(raw)));evrLE.PutUint32(h[80:],crc32.Checksum(raw,evrCRC));evrLE.PutUint32(h[84:],crc32.Checksum(h[:84],evrCRC))
 tail:=make([]byte,12);evrLE.PutUint64(tail,uint64(len(raw))+100);copy(tail[8:],"ENDR")
 for _,p:=range [][]byte{h,raw,tail}{if err:=writeEvidenceBytes(w,p);err!=nil{return err}}
 return nil
}
// ScanEVR1 validates contiguous batches without modifying the source. The
// callback receives a partial batch prefix with an empty BatchSHA256 on damage.
func ScanEVR1(ctx context.Context,path string,visit func(EVRIndex)error)(EVRScanResult,error){
 var result EVRScanResult
 f,err:=os.Open(path);if err!=nil{return result,err};defer f.Close()
 info,err:=f.Stat();if err!=nil{return result,err};if !info.Mode().IsRegular()||info.Size()>evrMaxFile{return result,errors.New("invalid EVR file size")}
 reader:=bufio.NewReaderSize(f,128<<10)
 var pending []EVRIndex
 var expected uint32
 var current EvidenceUID
 bh:=sha256.New()
 emit:=func(complete bool)error{
  hash:="";if complete{hash=hex.EncodeToString(bh.Sum(nil))}
  for _,row:=range pending{row.BatchSHA256=hash;if visit!=nil{if err:=visit(row);err!=nil{return err}}}
  pending=nil;expected=0;bh.Reset();return nil
 }
 fail:=func(issue string)(EVRScanResult,error){result.Issue=issue;if expected>uint32(len(pending)){result.MissingRecords=expected-uint32(len(pending))};return result,errors.Join(fmt.Errorf("%s at offset %d",issue,result.ValidEnd),emit(false))}
 h:=make([]byte,72);if _,err:=io.ReadFull(reader,h);err!=nil{return fail("TRUNCATED_HEADER")}
 if string(h[:8])!="MBRAW\x00\x00\x00"||evrLE.Uint16(h[8:])!=1||evrLE.Uint16(h[10:])!=72||evrLE.Uint64(h[12:])!=1||evrLE.Uint64(h[60:])!=0||crc32.Checksum(h[:68],evrCRC)!=evrLE.Uint32(h[68:]){return fail("INVALID_HEADER")}
 var volume,file EvidenceUID;copy(volume[:],h[20:36]);copy(file[:],h[36:52]);result.ValidEnd=72
 seen:=map[EvidenceUID]bool{}
 batches:=map[EvidenceUID]bool{}
 for{
  if err:=ctx.Err();err!=nil{return result,err}
  h:=make([]byte,88);n,err:=io.ReadFull(reader,h)
  if n==0&&err==io.EOF{if expected!=0{return fail("INCOMPLETE_BATCH")};return result,nil}
  if err!=nil{return fail("TRUNCATED_TAIL")}
  if string(h[:4])!="EVR1"||evrLE.Uint16(h[4:])!=1||evrLE.Uint16(h[6:])!=88||crc32.Checksum(h[:84],evrCRC)!=evrLE.Uint32(h[84:]){return fail("INVALID_RECORD_HEADER")}
  if evrLE.Uint64(h[40:])!=result.Records+1||h[64]<1||h[64]>3||h[65]!=0{return fail("INVALID_RECORD_SEQUENCE")}
  for _,b:=range h[66:72]{if b!=0{return fail("INVALID_RESERVED")}}
  var batch,capture EvidenceUID;copy(batch[:],h[8:24]);copy(capture[:],h[24:40])
  index,count:=evrLE.Uint32(h[48:]),evrLE.Uint32(h[52:])
  if count==0||count>500||index>=count{return fail("INVALID_BATCH_LAYOUT")}
  if expected==0{if index!=0||batches[batch]{return fail("INVALID_BATCH_SEQUENCE")};current=batch;expected=count;batches[batch]=true}
  if current!=batch||expected!=count||index!=uint32(len(pending)){return fail("INVALID_BATCH_SEQUENCE")}
  length:=evrLE.Uint64(h[72:]);if length>evrMaxPayload||int64(length)+100>info.Size()-result.ValidEnd{return fail("TRUNCATED_OR_OVERSIZED_PAYLOAD")}
  raw:=make([]byte,int(length));if _,err:=io.ReadFull(reader,raw);err!=nil{return fail("TRUNCATED_PAYLOAD")}
  crc:=crc32.Checksum(raw,evrCRC);if crc!=evrLE.Uint32(h[80:]){return fail("PAYLOAD_CRC_MISMATCH")}
  tail:=make([]byte,12);if _,err:=io.ReadFull(reader,tail);err!=nil{return fail("TRUNCATED_TAIL")}
  if evrLE.Uint64(tail)!=length+100||string(tail[8:])!="ENDR"{return fail("INVALID_TAIL")}
  if seen[capture]{return fail("DUPLICATE_CAPTURE_UID")};seen[capture]=true
  bh.Write(h);bh.Write(raw);bh.Write(tail)
  sum:=sha256.Sum256(raw)
  row:=EVRIndex{volume.String(),file.String(),capture.String(),batch.String(),result.Records+1,result.ValidEnd,result.ValidEnd+88,int64(length)+100,int64(length),int64(evrLE.Uint64(h[56:])),h[64],crc,hex.EncodeToString(sum[:]),"",index,count}
  pending=append(pending,row)
  result.Records++;result.ValidEnd+=row.RecordLen
  if uint32(len(pending))==expected{if err:=emit(true);err!=nil{return result,err}}
 }
}

// ExportEVR1 exports historical packet observations (not network segments).
// Legacy timestamps only have microsecond resolution; multiplication preserves
// that value, not an invented original nanosecond measurement.
func ExportEVR1(ctx context.Context,source,destination string)(EVRScanResult,error){
 var result EVRScanResult
 if err:=archiveNoDestination(destination);err!=nil{return result,err}
 v,err:=OpenEventVolume(source);if err!=nil{return result,err};defer v.Close()
 if !v.live{return result,errors.New("EVR export requires legacy packet tables")}
 tx,err:=v.db.BeginTx(ctx,nil);if err!=nil{return result,err};defer tx.Rollback()
 f,err:=os.CreateTemp(filepath.Dir(destination),".evr-*.tmp");if err!=nil{return result,err}
 name:=f.Name();defer os.Remove(name);defer f.Close()
 volume:=legacyEvidenceUID("modbus-volume:"+v.ID);file:=newEvidenceUID()
 if err:=writeEvidenceBytes(f,evrHeader(volume,file,time.Now().UnixMilli()));err!=nil{return result,err}
 var seq uint64;size:=int64(72)
 for _,table:=range []string{"packets","control_packets"}{
  rows,err:=tx.QueryContext(ctx,"SELECT id,time,direction,protocol,slave,tx_id,function,address,count,raw,raw_codec FROM "+table+" ORDER BY id")
  if err!=nil{return result,err}
  for rows.Next(){
   if err:=ctx.Err();err!=nil{rows.Close();return result,err}
   var id,us int64;var direction string;var p modbus.Packet;var fn byte;var codec int
   if err:=rows.Scan(&id,&us,&direction,&p.Mode,&p.Slave,&p.TxID,&fn,&p.Address,&p.Count,&p.Raw,&codec);err!=nil{rows.Close();return result,err}
   if p.Raw==nil&&codec!=codecAddressCount{continue}
   p.Function=modbus.FunctionCode(fn)
   raw,err:=decodePacket(p,codec);if err!=nil{rows.Close();return result,err}
   dir:=byte(0);switch string(direction){case "TX":dir=1;case "RX":dir=2;default:rows.Close();return result,errors.New("unsupported packet direction")}
   if size+int64(len(raw))+100>evrMaxFile{rows.Close();return result,errors.New("EVR export size limit exceeded")}
   seq++;size+=int64(len(raw))+100
   sum:=sha256.Sum256(raw);uid:=legacyEvidenceUID(fmt.Sprintf("%s:%s:%d:%d:%x",v.ID,table,id,us,sum))
   if err:=evrWriteRecord(f,newEvidenceUID(),uid,seq,time.UnixMicro(us).UnixNano(),dir,raw);err!=nil{rows.Close();return result,err}
  }
  err=rows.Err();rows.Close();if err!=nil{return result,err}
 }
 if err:=tx.Commit();err!=nil{return result,err}
 if err:=errors.Join(f.Sync(),f.Close());err!=nil{return result,err}
 result,err=ScanEVR1(ctx,name,nil);if err!=nil{return result,err}
 if result.Records!=seq||result.ValidEnd!=size{return result,errors.New("EVR verification mismatch")}
 return result,os.Link(name,destination)
}
