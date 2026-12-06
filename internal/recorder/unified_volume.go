package recorder

import (
 "context"
 "crypto/rand"
 "database/sql"
 "encoding/json"
 "errors"
 "fmt"
 "os"
 "path/filepath"
 "strings"
 "time"

 "modbus-ai-studio/internal/modbus"
)

// UnifiedEvent is the hot event row. Raw is only populated by a writer or
// explicit payload lookup, never by a list/search.
type UnifiedEvent struct {
 ID int64
 SessionUID, RequestID, Direction, Status, Summary, MetaJSON string
 CreatedAt int64
 RTTUS *int64
 PayloadLen int
 Raw []byte
}

type UnifiedSession struct {
 UID, Target, ConfigJSON string
 StartedAt int64
 EndedAt *int64
}

type UnifiedVolume struct {
 db *sql.DB
 ID string
 live bool
}

func (v *UnifiedVolume) Close() error { return v.db.Close() }

// OpenUnifiedVolume opens a previously exported volume read-only.
func OpenUnifiedVolume(path string) (*UnifiedVolume, error) {
 db, err := readDatabase(path)
 if err != nil { return nil, err }
 v := &UnifiedVolume{db:db}
 if err := db.QueryRow("SELECT id FROM volume_identity").Scan(&v.ID); err != nil {
  db.Close()
  return nil, err
 }
 return v,nil
}

func insertUnifiedSession(ctx context.Context, tx *sql.Tx, s UnifiedSession) (int64,error) {
 if s.ConfigJSON == "" { s.ConfigJSON = "{}" }
 res, err := tx.ExecContext(ctx, "INSERT INTO sessions(session_uid,protocol,target,config_json,started_at,ended_at) VALUES(?,'modbus',?,?,?,?)",s.UID,s.Target,s.ConfigJSON,s.StartedAt,s.EndedAt)
 if err != nil { return 0,err }
 return res.LastInsertId()
}

func insertUnifiedEvent(ctx context.Context, tx *sql.Tx, e UnifiedEvent) (int64,error) {
 if e.MetaJSON == "" { e.MetaJSON = "{}" }
 if e.Status == "" { e.Status = "SUCCESS" }
 var sid int64
 if err := tx.QueryRowContext(ctx,"SELECT id FROM sessions WHERE session_uid=?",e.SessionUID).Scan(&sid); err != nil { return 0,err }
 res,err := tx.ExecContext(ctx,"INSERT INTO events(session_id,request_id,direction,status,created_at,rtt_us,payload_len,summary,meta_json) VALUES(?,?,?,?,?,?,?,?,?)",sid,e.RequestID,e.Direction,e.Status,e.CreatedAt,e.RTTUS,len(e.Raw),e.Summary,e.MetaJSON)
 if err != nil { return 0,err }
 id,err := res.LastInsertId()
 if err != nil { return 0,err }
 if len(e.Raw)>0 {
  _,err=tx.ExecContext(ctx,"INSERT INTO event_payloads(event_id,raw_bytes) VALUES(?,?)",id,e.Raw)
 }
 return id,err
}

type UnifiedCursor struct { VolumeID string; EventID int64 }
type UnifiedFilter struct {
 Cursor UnifiedCursor
 SessionUID, Direction string
 ErrorsOnly bool
 FromMS, ToMS *int64
 Limit int
}

func (v *UnifiedVolume) QueryEventsCursor(ctx context.Context,f UnifiedFilter) ([]UnifiedEvent,error) {
 return v.query(ctx,f,"")
}
func (v *UnifiedVolume) SearchEventsFTS(ctx context.Context,f UnifiedFilter,term string) ([]UnifiedEvent,error) {
 if strings.TrimSpace(term)=="" || len(term)>1024 { return nil,errors.New("FTS query must contain 1-1024 bytes") }
 return v.query(ctx,f,term)
}
func (v *UnifiedVolume) query(ctx context.Context,f UnifiedFilter,term string) ([]UnifiedEvent,error) {
 if f.Cursor.EventID<0 || (f.Cursor.VolumeID!="" && f.Cursor.VolumeID!=v.ID) || (f.Cursor.EventID>0 && f.Cursor.VolumeID!=v.ID) { return nil,errors.New("cursor belongs to a different or invalid volume") }
 if f.Direction!="" && f.Direction!="TX" && f.Direction!="RX" && f.Direction!="SYS" { return nil,errors.New("invalid direction") }
 if f.Limit<=0 { f.Limit=100 }
 f.Limit=min(f.Limit,500)
 ctx,cancel:=context.WithTimeout(ctx,5*time.Second);defer cancel()
 table,fts:="events","events_fts"
 if v.live{table,fts="live_events","live_events_fts"}
 q:="SELECT e.id,s.session_uid,e.request_id,e.direction,e.status,e.created_at,e.rtt_us,e.payload_len,e.summary,e.meta_json FROM "+table+" e JOIN sessions s ON s.id=e.session_id WHERE 1=1"
 var args []any
 if f.Cursor.EventID>0 { q+=" AND e.id<?";args=append(args,f.Cursor.EventID) }
 if f.SessionUID!="" { q+=" AND s.session_uid=?";args=append(args,f.SessionUID) }
 if f.Direction!="" { q+=" AND e.direction=?";args=append(args,f.Direction) }
 if f.ErrorsOnly { q+=" AND e.status != 'SUCCESS'" }
 if f.FromMS!=nil { q+=" AND e.created_at>=?";args=append(args,*f.FromMS) }
 if f.ToMS!=nil { q+=" AND e.created_at<=?";args=append(args,*f.ToMS) }
 if term!="" { q+=" AND e.id IN (SELECT rowid FROM "+fts+" WHERE "+fts+" MATCH ?)";args=append(args,term) }
 q+=" ORDER BY e.id DESC LIMIT ?";args=append(args,f.Limit)
 rows,err:=v.db.QueryContext(ctx,q,args...)
 if err!=nil{return nil,err};defer rows.Close()
 var out []UnifiedEvent
 for rows.Next(){
  var e UnifiedEvent
  if err:=rows.Scan(&e.ID,&e.SessionUID,&e.RequestID,&e.Direction,&e.Status,&e.CreatedAt,&e.RTTUS,&e.PayloadLen,&e.Summary,&e.MetaJSON);err!=nil{return nil,err}
  out=append(out,e)
 }
 return out,rows.Err()
}
func (v *UnifiedVolume) GetEventPayload(ctx context.Context,volumeID string,eventID int64)([]byte,error){
 if volumeID!=v.ID || eventID<=0{return nil,errors.New("invalid payload volume or event ID")}
 ctx,cancel:=context.WithTimeout(ctx,5*time.Second);defer cancel()
 var raw []byte
 table:="event_payloads";if v.live{table="live_event_payloads"}
 err:=v.db.QueryRowContext(ctx,"SELECT raw_bytes FROM "+table+" WHERE event_id=?",eventID).Scan(&raw)
 return raw,err
}

// ExportUnifiedVolume converts one existing legacy volume using a consistent
// read transaction. It never replaces a destination or changes the source.
// The result is an explicit local export, not a live recorder replacement.
func ExportUnifiedVolume(ctx context.Context,source,destination string) error {
 if _,err:=os.Lstat(destination);err==nil{return errors.New("destination already exists")}else if !os.IsNotExist(err){return err}
 src,err:=readDatabase(source);if err!=nil{return err};defer src.Close()
 read,err:=src.BeginTx(ctx,&sql.TxOptions{ReadOnly:true});if err!=nil{return err};defer read.Rollback()
 tmp,err:=os.CreateTemp(filepath.Dir(destination),".unified-*.sqlite3");if err!=nil{return err}
 name:=tmp.Name();defer os.Remove(name)
 if err:=tmp.Close();err!=nil{return err}
 db,err:=sql.Open(driverName,fileURI(name)+"?mode=rw&_pragma=foreign_keys(1)&_pragma=journal_mode(DELETE)&_pragma=synchronous(FULL)");if err!=nil{return err}
 db.SetMaxOpenConns(1);defer db.Close()
 write,err:=db.BeginTx(ctx,nil);if err!=nil{return err};defer write.Rollback()
 if _,err:=write.ExecContext(ctx,unifiedSchema);err!=nil{return err}
 if _,err:=write.ExecContext(ctx,"INSERT INTO volume_identity(id) VALUES(?);",rand.Text());err!=nil{return err}
 if _,err:=write.ExecContext(ctx,"INSERT INTO schema_migrations(version,applied_at) VALUES(160,?)",time.Now().UnixMilli());err!=nil{return err}
 if err:=convertLegacy(ctx,read,write);err!=nil{return err}
 if _,err:=write.ExecContext(ctx,"INSERT INTO events_fts(events_fts) VALUES('rebuild')");err!=nil{return err}
 if err:=write.Commit();err!=nil{return err}
 var integrity string
 if err:=db.QueryRowContext(ctx,"PRAGMA integrity_check").Scan(&integrity);err!=nil{return err}
 if integrity!="ok"{return fmt.Errorf("export integrity: %s",integrity)}
 var violations int
 if err:=db.QueryRowContext(ctx,"SELECT count(*) FROM pragma_foreign_key_check").Scan(&violations);err!=nil{return err}
 if violations!=0{return errors.New("export foreign key check failed")}
 if err:=db.Close();err!=nil{return err}
 f,err:=os.OpenFile(name,os.O_RDWR,0);if err!=nil{return err}
 syncErr:=f.Sync();closeErr:=f.Close();if err:=errors.Join(syncErr,closeErr);err!=nil{return err}
 // Link is an atomic no-replace publication on supported filesystems.
 // Fail safely on filesystems without hard links; never overwrite a file.
 return os.Link(name,destination)
}

func convertLegacy(ctx context.Context,read,write *sql.Tx) error {
 query:=func(q string,args ...any)(*sql.Rows,error){return read.QueryContext(ctx,q,args...)}
 columns,err:=queryColumns(query,"sessions");if err!=nil{return err}
 uidExpr:="printf('modbus-legacy-%016x-%016x',id,started_at)"
 if columns["session_uid"]{uidExpr="coalesce(nullif(session_uid,''),"+uidExpr+")"}
 rows,err:=query("SELECT id,"+uidExpr+",target,protocol,window,started_at,ended_at FROM sessions ORDER BY id");if err!=nil{return err}
 ids:=map[int64]string{}
 for rows.Next(){
  var id int64;var s UnifiedSession;var proto string;var window int
  if err:=rows.Scan(&id,&s.UID,&s.Target,&proto,&window,&s.StartedAt,&s.EndedAt);err!=nil{rows.Close();return err}
  meta,_:=json.Marshal(map[string]any{"legacy_protocol":proto,"legacy_window":window})
  s.ConfigJSON=string(meta)
  if _,err:=insertUnifiedSession(ctx,write,s);err!=nil{rows.Close();return err}
  ids[id]=s.UID
 }
 err=rows.Err();rows.Close();if err!=nil{return err}
 for _,table:=range []string{"packets","control_packets"}{
  var exists int
  if err:=read.QueryRowContext(ctx,"SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?",table).Scan(&exists);err!=nil{return err}
  if exists==0{if table=="packets"{return errors.New("legacy packets table missing")};continue}
  cols,err:=queryColumns(query,table);if err!=nil{return err}
  conn,codec,group:="''","0","''"
  if cols["connection_id"]{conn="connection_id"};if cols["raw_codec"]{codec="raw_codec"};if cols["control_group"]{group="control_group"}
  rr,err:=query("SELECT id,session_id,time,request_id,direction,protocol,slave,tx_id,function,address,count,raw,status,rtt_us,error,"+conn+","+codec+","+group+" FROM "+table+" ORDER BY id");if err!=nil{return err}
  for rr.Next(){
   var p modbus.Packet;var id,sid,us int64;var rtt sql.NullInt64;var c int;var msg sql.NullString
   if err:=rr.Scan(&id,&sid,&us,&p.RequestID,&p.Dir,&p.Mode,&p.Slave,&p.TxID,&p.Function,&p.Address,&p.Count,&p.Raw,&p.Status,&rtt,&msg,&p.ConnectionID,&c,&p.ControlGroup);err!=nil{rr.Close();return err}
   raw,err:=decodePacket(p,c);if err!=nil{rr.Close();return err}
   meta,_:=json.Marshal(map[string]any{"legacy_table":table,"legacy_id":id,"captured_at_us":us,"connection_id":p.ConnectionID,"slave":p.Slave,"transaction_id":p.TxID,"function":p.Function,"address":p.Address,"count":p.Count,"control_group":p.ControlGroup,"legacy_status":p.Status,"legacy_rtt_us":rtt,"error":msg.String})
   status:=string(p.Status);if p.Dir==modbus.DirTX && p.Status==modbus.StatusSent{status="SUCCESS"}
   e:=UnifiedEvent{SessionUID:ids[sid],RequestID:fmt.Sprintf("%s:%d",p.ConnectionID,p.RequestID),Direction:string(p.Dir),Status:status,CreatedAt:time.UnixMicro(us).UnixMilli(),Summary:fmt.Sprintf("FC%02X %s %s",byte(p.Function),p.Status,msg.String),MetaJSON:string(meta),Raw:raw}
   // Legacy zero could be unmeasured; do not fabricate measured zero.
   if p.Dir==modbus.DirRX && rtt.Valid && rtt.Int64>0{e.RTTUS=&rtt.Int64}
   if _,err:=insertUnifiedEvent(ctx,write,e);err!=nil{rr.Close();return err}
  }
  err=rr.Err();rr.Close();if err!=nil{return err}
 }
 cols,err:=queryColumns(query,"events");if err!=nil{return err}
 col:=func(name,fallback string)string{if cols[name]{return name};return fallback}
 rr,err:=query("SELECT id,session_id,time,kind,detail,"+col("window","0")+","+col("analysis","''")+","+col("tx","NULL")+","+col("rx","NULL")+","+col("data_codec","0")+" FROM events ORDER BY id");if err!=nil{return err}
 defer rr.Close()
 for rr.Next(){
  var id,sid,ms int64;var e Event;var stored storedEvent
  if err:=rr.Scan(&id,&sid,&ms,&e.Kind,&stored.detail,&e.Window,&stored.analysis,&stored.tx,&stored.rx,&stored.codec);err!=nil{return err}
  if err:=restoreEvent(&e,stored);err!=nil{return err}
  status:="SUCCESS";if e.Kind==EventConnectFail||e.Kind==EventReadFail||e.Kind==EventDisconnect{status=e.Kind}
  meta,_:=json.Marshal(map[string]any{"legacy_table":"events","legacy_id":id,"kind":e.Kind,"window":e.Window,"analysis":e.Analysis})
  eventID,err:=insertUnifiedEvent(ctx,write,UnifiedEvent{SessionUID:ids[sid],Direction:"SYS",Status:status,CreatedAt:ms,Summary:e.Detail,MetaJSON:string(meta)})
  if err!=nil{return err}
  if len(e.TX)+len(e.RX)>0{
   if _,err:=write.ExecContext(ctx,"INSERT INTO legacy_event_evidence(event_id,tx,rx) VALUES(?,?,?)",eventID,e.TX,e.RX);err!=nil{return err}
  }
 }
 return rr.Err()
}

// OpenEventVolume supports both exported v1.6 and compatibility live volumes.
// Legacy volumes without a projection must be explicitly exported first.
func OpenEventVolume(path string)(*UnifiedVolume,error){
 db,err:=readDatabase(path);if err!=nil{return nil,err}
 v,err:=eventVolumeFromDB(db)
 if err!=nil{db.Close();return nil,err}
 return v,nil
}

func eventVolumeFromDB(db *sql.DB)(*UnifiedVolume,error){
 var live int
 if err:=db.QueryRow("SELECT count(*) FROM sqlite_master WHERE type='table' AND name='live_volume_identity'").Scan(&live);err!=nil{return nil,err}
 v:=&UnifiedVolume{db:db,live:live==1}
 q:="SELECT id FROM volume_identity"
 if v.live{q="SELECT id FROM live_volume_identity WHERE singleton=1"}
 if err:=db.QueryRow(q).Scan(&v.ID);err!=nil{return nil,fmt.Errorf("event volume identity unavailable: %w",err)}
 if v.ID==""{return nil,errors.New("empty event volume identity")}
 return v,nil
}
