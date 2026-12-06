package recorder

import (
 "context"
 "encoding/binary"
 "errors"
 "io"
 "os"
 "path/filepath"

 "modbus-ai-studio/internal/transport"
)

type PCAPNGExportResult struct {
 Packets int64 `json:"packets"`
 TruncatedPackets int64 `json:"truncated_packets"`
 StatusObservations int64 `json:"status_observations"`
 ApplicationObservations int64 `json:"application_observations"`
 Bytes int64 `json:"bytes"`
}
type pcapngWriter struct {
 w io.Writer
 links map[int]uint32
 result PCAPNGExportResult
}
func (p *pcapngWriter) block(kind uint32,body []byte)error{
 n:=12+((len(body)+3)&^3)
 if p.result.Bytes+int64(n)>evrMaxFile{return errors.New("PCAPNG export limit exceeded")}
 data:=make([]byte,n);binary.LittleEndian.PutUint32(data,kind);binary.LittleEndian.PutUint32(data[4:],uint32(n));copy(data[8:],body);binary.LittleEndian.PutUint32(data[n-4:],uint32(n))
 if err:=writeEvidenceBytes(p.w,data);err!=nil{return err};p.result.Bytes+=int64(n);return nil
}
func (p *pcapngWriter) start()error{
 p.links=map[int]uint32{}
 body:=make([]byte,16);evrLE.PutUint32(body,0x1a2b3c4d);evrLE.PutUint16(body[4:],1);evrLE.PutUint64(body[8:],^uint64(0))
 return p.block(0x0a0d0d0a,body)
}
func (p *pcapngWriter) record(r transport.CaptureRecord)error{
 switch r.Layer{
 case "APP":p.result.ApplicationObservations++;return nil
 case "STATUS":p.result.StatusObservations++;return nil
 case "NETWORK":
 default:return errors.New("unknown capture layer")
 }
 if r.LinkType<0||r.LinkType>65535||len(r.Raw)>4<<20||r.OriginalLength<len(r.Raw)||uint64(r.OriginalLength)>0xffffffff||r.Time.UnixNano()<0{return errors.New("invalid network observation")}
 iface,ok:=p.links[r.LinkType]
 if !ok{
  iface=uint32(len(p.links));p.links[r.LinkType]=iface
  body:=make([]byte,20);evrLE.PutUint16(body,uint16(r.LinkType));evrLE.PutUint32(body[4:],4<<20)
  // if_tsresol option 9: decimal nanoseconds; end of options.
  evrLE.PutUint16(body[8:],9);evrLE.PutUint16(body[10:],1);body[12]=9
  if err:=p.block(1,body);err!=nil{return err}
 }
 ns:=uint64(r.Time.UnixNano())
 body:=make([]byte,20+len(r.Raw));evrLE.PutUint32(body,iface);evrLE.PutUint32(body[4:],uint32(ns>>32));evrLE.PutUint32(body[8:],uint32(ns));evrLE.PutUint32(body[12:],uint32(len(r.Raw)));evrLE.PutUint32(body[16:],uint32(r.OriginalLength));copy(body[20:],r.Raw)
 if err:=p.block(6,body);err!=nil{return err}
 p.result.Packets++;if r.OriginalLength>len(r.Raw){p.result.TruncatedPackets++}
 return nil
}
// ExportPCAPNG exports only actual NETWORK capture records, preserving link
// type, timestamps, captured/original lengths and every observed byte.
func ExportPCAPNG(ctx context.Context,source,destination string)(PCAPNGExportResult,error){
 var result PCAPNGExportResult
 if err:=archiveNoDestination(destination);err!=nil{return result,err}
 db,err:=readDatabase(source);if err!=nil{return result,err};defer db.Close()
 rows,err:=db.QueryContext(ctx,"SELECT first_ns,record_count,codec,data FROM capture_blocks ORDER BY id");if err!=nil{return result,err};defer rows.Close()
 f,err:=os.CreateTemp(filepath.Dir(destination),".pcapng-*.tmp");if err!=nil{return result,err}
 name:=f.Name();defer os.Remove(name);defer f.Close()
 p:=pcapngWriter{w:f};if err:=p.start();err!=nil{return result,err}
 for rows.Next(){
  var first int64;var count,codec int;var data []byte
  if err:=rows.Scan(&first,&count,&codec,&data);err!=nil{return result,err}
  raw,err:=decodeData(data,codec);if err!=nil{return result,err}
  if err:=decodeCaptureBlock(raw,first,count,func(r transport.CaptureRecord)error{
   if err:=ctx.Err();err!=nil{return err};return p.record(r)
  });err!=nil{return result,err}
 }
 if err:=rows.Err();err!=nil{return result,err}
 if p.result.Packets==0{return p.result,errors.New("no actual network packets captured")}
 if err:=errors.Join(f.Sync(),f.Close());err!=nil{return result,err}
 return p.result,os.Link(name,destination)
}
