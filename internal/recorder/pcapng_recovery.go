package recorder

import (
 "bufio"
 "context"
 "crypto/sha256"
 "database/sql"
 "encoding/hex"
 "errors"
 "fmt"
 "io"
 "os"
 "path/filepath"
)

type PCAPNGIndex struct {
 Seq int64
 BlockOffset,PayloadOffset int64
 BlockLen,CapturedLen,OriginalLen uint32
 InterfaceID uint32
 LinkType uint16
 TimestampNS uint64
 SHA256 string
}
type PCAPNGScanResult struct {
 Packets int64 `json:"packets"`
 ValidEnd int64 `json:"valid_end"`
 Issue string `json:"issue,omitempty"`
}

// ScanPCAPNG supports the recorder's little-endian, single-section,
// nanosecond-resolution SHB/IDB/EPB subset. Other valid PCAPNG dialects
// are explicitly unsupported, not interpreted as recorder evidence.
func ScanPCAPNG(ctx context.Context,path string,visit func(PCAPNGIndex)error)(PCAPNGScanResult,error){
 var result PCAPNGScanResult
 info,err:=os.Lstat(path);if err!=nil{return result,err}
 if !info.Mode().IsRegular()||info.Size()>evrMaxFile{return result,errors.New("invalid PCAPNG file")}
 f,err:=os.Open(path);if err!=nil{return result,err};defer f.Close()
 reader:=bufio.NewReaderSize(f,128<<10)
 fail:=func(issue string)(PCAPNGScanResult,error){result.Issue=issue;return result,fmt.Errorf("%s at %d",issue,result.ValidEnd)}
 type iface struct{link uint16;snap uint32}
 var interfaces []iface
 section:=false
 for{
  if err:=ctx.Err();err!=nil{return result,err}
  var h [8]byte
  n,err:=io.ReadFull(reader,h[:])
  if n==0&&err==io.EOF{if !section{return fail("MISSING_SECTION")};return result,nil}
  if err!=nil{return fail("TRUNCATED_BLOCK_HEADER")}
  kind,size:=evrLE.Uint32(h[:]),evrLE.Uint32(h[4:])
  if size<12||size%4!=0||size>4<<20+64{return fail("INVALID_BLOCK_LENGTH")}
  if int64(size)>info.Size()-result.ValidEnd{return fail("TRUNCATED_BLOCK")}
  data:=make([]byte,int(size)-8)
  if _,err:=io.ReadFull(reader,data);err!=nil{return fail("TRUNCATED_BLOCK")}
  if evrLE.Uint32(data[len(data)-4:])!=size{return fail("BLOCK_LENGTH_MISMATCH")}
  body:=data[:len(data)-4]
  switch kind{
  case 0x0a0d0d0a:
   if section||len(body)!=16||evrLE.Uint32(body)!=0x1a2b3c4d||evrLE.Uint16(body[4:])!=1||evrLE.Uint16(body[6:])!=0||evrLE.Uint64(body[8:])!=^uint64(0){return fail("UNSUPPORTED_SECTION")}
   section=true
  case 1:
   if !section||len(body)!=20||evrLE.Uint16(body[2:])!=0||evrLE.Uint16(body[8:])!=9||evrLE.Uint16(body[10:])!=1||body[12]!=9||evrLE.Uint32(body[16:])!=0{return fail("UNSUPPORTED_INTERFACE")}
   snap:=evrLE.Uint32(body[4:])
   if snap==0||snap>4<<20||len(interfaces)>=65536{return fail("INVALID_SNAPLEN")}
   interfaces=append(interfaces,iface{evrLE.Uint16(body),snap})
  case 6:
   if !section||len(body)<20{return fail("INVALID_PACKET_HEADER")}
   id:=evrLE.Uint32(body)
   caplen,orig:=evrLE.Uint32(body[12:]),evrLE.Uint32(body[16:])
   if uint64(id)>=uint64(len(interfaces))||caplen>orig||caplen>interfaces[id].snap||uint64(len(body))!=20+((uint64(caplen)+3)&^uint64(3)){return fail("INVALID_PACKET_LENGTH")}
   raw:=body[20:20+int(caplen)]
   hash:=sha256.Sum256(raw)
   ts:=uint64(evrLE.Uint32(body[4:]))<<32|uint64(evrLE.Uint32(body[8:]))
   if ts>uint64(1<<63-1){return fail("TIMESTAMP_OUT_OF_RANGE")}
   row:=PCAPNGIndex{result.Packets+1,result.ValidEnd,result.ValidEnd+28,size,caplen,orig,id,interfaces[id].link,ts,hex.EncodeToString(hash[:])}
   if visit!=nil{if err:=visit(row);err!=nil{return result,err}}
   result.Packets++
  default:return fail("UNSUPPORTED_BLOCK")
  }
  result.ValidEnd+=int64(size)
 }
}

// RecoverPCAPNGIndex builds a separate, no-overwrite SQLite index of the
// verified prefix. Corrupt tails remain untouched and are marked PARTIAL.
func RecoverPCAPNGIndex(ctx context.Context,source,destination string)(PCAPNGScanResult,error){
 var result PCAPNGScanResult
 if err:=archiveNoDestination(destination);err!=nil{return result,err}
 before,size,err:=archiveDigest(ctx,source,evrMaxFile);if err!=nil{return result,err}
 dir,err:=os.MkdirTemp(filepath.Dir(destination),".pcap-index-");if err!=nil{return result,err};defer os.RemoveAll(dir)
 temp:=filepath.Join(dir,"index.sqlite")
 db,err:=sql.Open(driverName,fileURI(temp)+"?_pragma=synchronous(FULL)");if err!=nil{return result,err};defer db.Close()
 db.SetMaxOpenConns(1)
 tx,err:=db.BeginTx(ctx,nil);if err!=nil{return result,err};defer tx.Rollback()
 if _,err:=tx.ExecContext(ctx,`CREATE TABLE pcapng_packets(seq INTEGER PRIMARY KEY,block_offset INTEGER NOT NULL,payload_offset INTEGER NOT NULL,block_len INTEGER NOT NULL,captured_len INTEGER NOT NULL,original_len INTEGER NOT NULL,interface_id INTEGER NOT NULL,link_type INTEGER NOT NULL,timestamp_ns INTEGER NOT NULL,sha256 TEXT NOT NULL) STRICT;
 CREATE TABLE pcapng_source(sha256 TEXT NOT NULL,size_bytes INTEGER NOT NULL,valid_end INTEGER NOT NULL,packet_count INTEGER NOT NULL,status TEXT NOT NULL,issue TEXT NOT NULL) STRICT;`);err!=nil{return result,err}
 stmt,err:=tx.PrepareContext(ctx,"INSERT INTO pcapng_packets VALUES(?,?,?,?,?,?,?,?,?,?)");if err!=nil{return result,err}
 result,scanErr:=ScanPCAPNG(ctx,source,func(p PCAPNGIndex)error{
  _,err:=stmt.ExecContext(ctx,p.Seq,p.BlockOffset,p.PayloadOffset,p.BlockLen,p.CapturedLen,p.OriginalLen,p.InterfaceID,p.LinkType,p.TimestampNS,p.SHA256);return err
 })
 if err:=stmt.Close();err!=nil{return result,err}
 if scanErr!=nil&&(result.Issue==""||result.ValidEnd==0){return result,scanErr}
 after,n,err:=archiveDigest(ctx,source,evrMaxFile);if err!=nil{return result,err}
 if before!=after||size!=n{return result,errors.New("PCAPNG changed during recovery")}
 state:="VERIFIED";if scanErr!=nil{state="PARTIAL"}
 if _,err:=tx.ExecContext(ctx,"INSERT INTO pcapng_source VALUES(?,?,?,?,?,?)",before,size,result.ValidEnd,result.Packets,state,result.Issue);err!=nil{return result,err}
 if err:=tx.Commit();err!=nil{return result,err}
 var check string
 if err:=db.QueryRowContext(ctx,"PRAGMA quick_check").Scan(&check);err!=nil{return result,err}
 if check!="ok"{return result,errors.New("PCAPNG index quick_check failed")}
 if err:=db.Close();err!=nil{return result,err}
 if err:=archiveSync(temp);err!=nil{return result,err}
 if err:=os.Link(temp,destination);err!=nil{return result,err}
 return result,nil
}
