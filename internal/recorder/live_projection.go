package recorder

import (
 "database/sql"
 "encoding/json"
 "fmt"
 "strings"
 "modbus-ai-studio/internal/modbus"
)

// Compatibility projection: new packet and system log rows are committed with
// the original row in the SAME volume/transaction. The original tables remain
// authoritative; large SYS evidence stays there, never duplicated in the hot table.
const liveProjectionSchema = `
CREATE TABLE IF NOT EXISTS live_volume_identity (singleton INTEGER PRIMARY KEY CHECK(singleton=1), id TEXT NOT NULL UNIQUE) STRICT;
CREATE TABLE IF NOT EXISTS live_event_sequence (singleton INTEGER PRIMARY KEY CHECK(singleton=1), highwater INTEGER NOT NULL CHECK(highwater>=0)) STRICT;
CREATE TABLE IF NOT EXISTS live_events (
 id INTEGER PRIMARY KEY,
 session_id INTEGER NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
 source_table TEXT NOT NULL CHECK(source_table IN ('packets','control_packets','events')),
 source_id INTEGER NOT NULL,
 request_id TEXT NOT NULL DEFAULT '',
 direction TEXT NOT NULL CHECK(direction IN ('TX','RX','SYS')),
 status TEXT NOT NULL,
 created_at INTEGER NOT NULL,
 rtt_us INTEGER CHECK(rtt_us>=0),
 payload_len INTEGER NOT NULL DEFAULT 0,
 summary TEXT NOT NULL DEFAULT '',
 meta_json TEXT NOT NULL DEFAULT '{}',
 UNIQUE(source_table,source_id)
) STRICT;
CREATE TABLE IF NOT EXISTS live_event_payloads (
 event_id INTEGER PRIMARY KEY REFERENCES live_events(id) ON DELETE CASCADE,
 raw_bytes BLOB NOT NULL
) STRICT;
CREATE INDEX IF NOT EXISTS live_events_session_id ON live_events(session_id,id DESC);
CREATE INDEX IF NOT EXISTS live_events_time_id ON live_events(created_at,id);
CREATE INDEX IF NOT EXISTS live_events_errors ON live_events(session_id,id DESC) WHERE status!='SUCCESS';
CREATE INDEX IF NOT EXISTS live_events_request ON live_events(session_id,request_id) WHERE request_id!='';
CREATE INDEX IF NOT EXISTS live_events_direction ON live_events(session_id,direction,id DESC);
CREATE VIRTUAL TABLE IF NOT EXISTS live_events_fts USING fts5(summary,content='live_events',content_rowid='id',tokenize='unicode61');
CREATE TRIGGER IF NOT EXISTS live_fts_insert AFTER INSERT ON live_events BEGIN
 INSERT INTO live_events_fts(rowid,summary) VALUES(new.id,new.summary);
END;
CREATE TRIGGER IF NOT EXISTS live_fts_delete AFTER DELETE ON live_events BEGIN
 INSERT INTO live_events_fts(live_events_fts,rowid,summary) VALUES('delete',old.id,old.summary);
END;
CREATE TRIGGER IF NOT EXISTS live_fts_update AFTER UPDATE OF summary ON live_events BEGIN
 INSERT INTO live_events_fts(live_events_fts,rowid,summary) VALUES('delete',old.id,old.summary);
 INSERT INTO live_events_fts(rowid,summary) VALUES(new.id,new.summary);
END;
CREATE TRIGGER IF NOT EXISTS live_prune_packets AFTER DELETE ON packets BEGIN
 DELETE FROM live_events WHERE source_table='packets' AND source_id=old.id;
END;
CREATE TRIGGER IF NOT EXISTS live_prune_controls AFTER DELETE ON control_packets BEGIN
 DELETE FROM live_events WHERE source_table='control_packets' AND source_id=old.id;
END;
CREATE TRIGGER IF NOT EXISTS live_prune_logs AFTER DELETE ON events BEGIN
 DELETE FROM live_events WHERE source_table='events' AND source_id=old.id;
END;
CREATE VIEW IF NOT EXISTS v_live_events_readable AS
 SELECT e.id,s.session_uid,s.protocol,s.target,e.created_at,e.request_id,e.direction,e.status,e.rtt_us,e.payload_len,e.summary,e.meta_json,hex(p.raw_bytes) AS payload_hex
 FROM live_events e JOIN sessions s ON s.id=e.session_id LEFT JOIN live_event_payloads p ON p.event_id=e.id;
CREATE VIEW IF NOT EXISTS v_live_session_stats AS
 SELECT s.id AS session_id,s.session_uid,s.protocol,s.target,count(e.id) AS total_events,
 count(CASE WHEN e.status!='SUCCESS' THEN 1 END) AS error_events,
 coalesce(round(100.0*count(CASE WHEN e.status!='SUCCESS' THEN 1 END)/nullif(count(e.id),0),2),0.0) AS error_rate_pct,
 avg(CASE WHEN e.direction='RX' THEN e.rtt_us END) AS avg_rtt_us,
 max(CASE WHEN e.direction='RX' THEN e.rtt_us END) AS max_rtt_us
 FROM sessions s LEFT JOIN live_events e ON e.session_id=s.id GROUP BY s.id;
CREATE VIEW IF NOT EXISTS v_live_recent_errors AS
 SELECT e.id,s.session_uid,s.protocol,s.target,e.created_at,e.status,e.rtt_us,e.summary FROM live_events e JOIN sessions s ON s.id=e.session_id
 WHERE e.status!='SUCCESS' ORDER BY e.id DESC LIMIT 500;
`

func projectionSummary(s string) string {
 // Bound indexing overhead; full original detail stays in the legacy table.
 s=strings.ToValidUTF8(s,"�")
 if len(s)>4096 {
  s=strings.ToValidUTF8(s[:4096],"")
 }
 return s
}
// Keep SQL parameter counts below even the older SQLite limit of 999.
const liveProjectionChunk = 64
type liveProjectionStatements struct {
 tx *sql.Tx
 args []any
 raw [][]byte
 eventStmt, payloadStmt *sql.Stmt
}
func prepareLiveProjection(tx *sql.Tx) (*liveProjectionStatements,error) {
 e,err:=tx.Prepare("INSERT INTO live_events(id,session_id,source_table,source_id,request_id,direction,status,created_at,rtt_us,payload_len,summary,meta_json) VALUES "+multiValues("(?,?,?,?,?,?,?,?,?,?,?,?)",liveProjectionChunk))
 if err!=nil{return nil,err}
 p,err:=tx.Prepare("INSERT INTO live_event_payloads(event_id,raw_bytes) VALUES "+multiValues("(?,?)",liveProjectionChunk))
 if err!=nil{e.Close();return nil,err}
 return &liveProjectionStatements{tx:tx,args:make([]any,0,liveProjectionChunk*11),raw:make([][]byte,0,liveProjectionChunk),eventStmt:e,payloadStmt:p},nil
}
func (s *liveProjectionStatements) close(){ clear(s.args);clear(s.raw);s.eventStmt.Close();s.payloadStmt.Close() }

func multiValues(row string,n int) string {
 return strings.TrimSuffix(strings.Repeat(row+",",n),",")
}

func (s *liveProjectionStatements) flush() error {
 n:=len(s.args)/11
 if n==0{return nil}
 first,err:=reserveLiveIDs(s.tx,n)
 if err!=nil{return err}
 args:=make([]any,0,n*12)
 for i:=0;i<n;i++{args=append(args,first+int64(i));args=append(args,s.args[i*11:(i+1)*11]...)}
 if len(s.raw)!=n{return fmt.Errorf("live projection payload count mismatch")}
 // IDs are explicitly reserved in the same transaction, not inferred from
 // SQLite RETURNING order. Payloads reference exactly those inserted IDs.
 if n==liveProjectionChunk{
  if _,err:=s.eventStmt.Exec(args...);err!=nil{return err}
 }else{
  if _,err:=s.tx.Exec("INSERT INTO live_events(id,session_id,source_table,source_id,request_id,direction,status,created_at,rtt_us,payload_len,summary,meta_json) VALUES "+multiValues("(?,?,?,?,?,?,?,?,?,?,?,?)",n),args...);err!=nil{return err}
 }
 payload:=make([]any,0,n*2)
 for i,data:=range s.raw{if len(data)>0{payload=append(payload,first+int64(i),data)}}
 if len(payload)==liveProjectionChunk*2{
  if _,err:=s.payloadStmt.Exec(payload...);err!=nil{return err}
 }else if len(payload)>0{
  if _,err:=s.tx.Exec("INSERT INTO live_event_payloads(event_id,raw_bytes) VALUES "+multiValues("(?,?)",len(payload)/2),payload...);err!=nil{return err}
 }
 clear(s.args);s.args=s.args[:0];clear(s.raw);s.raw=s.raw[:0]
 return nil
}

type packetProjectionMetadata struct {
 LegacyStatus modbus.Status `json:"legacy_status"`
 ConnectionID string `json:"connection_id"`
 ControlGroup string `json:"control_group"`
 Function modbus.FunctionCode `json:"function"`
 Slave byte `json:"slave"`
 Address uint16 `json:"address"`
 Count uint16 `json:"count"`
 CapturedAtUS int64 `json:"captured_at_us"`
}

func (s *liveProjectionStatements) packet(session,source int64,p modbus.Packet) error {
 table:="packets";if p.IsControl(){table="control_packets"}
 return s.packetFrom(table,session,source,p)
}
func (s *liveProjectionStatements) packetFrom(table string,session,source int64,p modbus.Packet) error {
 direction:=string(p.Dir)
 if direction!="TX"&&direction!="RX"{direction="SYS"}
 status:=string(p.Status);if status=="" || (direction=="TX" && p.Status==modbus.StatusSent){status="SUCCESS"}
 var rtt any
 if direction=="RX" && p.RTT>0 {rtt=p.RTT.Microseconds()}
 msg:="";if p.Err!=nil{msg=p.Err.Error()}
 meta,err:=json.Marshal(packetProjectionMetadata{p.Status,p.ConnectionID,p.ControlGroup,p.Function,p.Slave,p.Address,p.Count,p.Time.UnixMicro()})
 if err!=nil{return err}
 s.args=append(s.args,session,table,source,fmt.Sprintf("%s:%d",p.ConnectionID,p.RequestID),direction,status,p.Time.UnixMilli(),rtt,len(p.Raw),projectionSummary(fmt.Sprintf("FC%02X %s %s",byte(p.Function),p.Status,msg)),string(meta))
 if len(p.Raw)>0 && len(p.Raw)<=4096 {s.raw=append(s.raw,p.Raw)}else{s.raw=append(s.raw,nil)}
 if len(s.args)/11>=liveProjectionChunk{return s.flush()}
 return nil
}
func projectLog(tx *sql.Tx,session,source int64,e Event)error{
 status:="SUCCESS";if e.Kind==EventConnectFail||e.Kind==EventReadFail||e.Kind==EventDisconnect{status=e.Kind}
 meta,err:=json.Marshal(map[string]any{"kind":e.Kind,"window":e.Window,"legacy_evidence":true})
 if err!=nil{return err}
 id,err:=reserveLiveIDs(tx,1);if err!=nil{return err}
 _,err=tx.Exec("INSERT INTO live_events(id,session_id,source_table,source_id,direction,status,created_at,payload_len,summary,meta_json) VALUES(?,?, 'events', ?, 'SYS',?,?,?,?,?)",id,session,source,status,e.Time.UnixMilli(),len(e.TX)+len(e.RX),projectionSummary(e.Detail),string(meta))
 return err
}

func reserveLiveIDs(tx *sql.Tx,n int)(int64,error){
 var end int64
 err:=tx.QueryRow("UPDATE live_event_sequence SET highwater=highwater+? WHERE singleton=1 AND highwater<=9223372036854775807-? RETURNING highwater",n,n).Scan(&end)
 return end-int64(n)+1,err
}
