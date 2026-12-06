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
func projectPacket(tx *sql.Tx, session, source int64,p modbus.Packet) error {
 table:="packets";if p.IsControl(){table="control_packets"}
 direction:=string(p.Dir)
 if direction!="TX"&&direction!="RX"{direction="SYS"}
 status:=string(p.Status);if status=="" || (direction=="TX" && p.Status==modbus.StatusSent){status="SUCCESS"}
 var rtt any
 if direction=="RX" && p.RTT>0 {rtt=p.RTT.Microseconds()}
 msg:="";if p.Err!=nil{msg=p.Err.Error()}
 meta,err:=json.Marshal(map[string]any{"legacy_status":p.Status,"connection_id":p.ConnectionID,"control_group":p.ControlGroup,"function":p.Function,"slave":p.Slave,"address":p.Address,"count":p.Count,"captured_at_us":p.Time.UnixMicro()})
 if err!=nil{return err}
 res,err:=tx.Exec("INSERT INTO live_events(session_id,source_table,source_id,request_id,direction,status,created_at,rtt_us,payload_len,summary,meta_json) VALUES(?,?,?,?,?,?,?,?,?,?,?)",session,table,source,fmt.Sprintf("%s:%d",p.ConnectionID,p.RequestID),direction,status,p.Time.UnixMilli(),rtt,len(p.Raw),projectionSummary(fmt.Sprintf("FC%02X %s %s",p.Function,p.Status,msg)),string(meta))
 if err!=nil{return err}
 if len(p.Raw)>0 && len(p.Raw)<=4096 {
  id,err:=res.LastInsertId();if err!=nil{return err}
  _,err=tx.Exec("INSERT INTO live_event_payloads(event_id,raw_bytes) VALUES(?,?)",id,p.Raw)
  return err
 }
 // Oversized diagnostic payload remains available in the original packet row.
 return nil
}
func projectLog(tx *sql.Tx,session,source int64,e Event)error{
 status:="SUCCESS";if e.Kind==EventConnectFail||e.Kind==EventReadFail||e.Kind==EventDisconnect{status=e.Kind}
 meta,err:=json.Marshal(map[string]any{"kind":e.Kind,"window":e.Window,"legacy_evidence":true})
 if err!=nil{return err}
 _,err=tx.Exec("INSERT INTO live_events(session_id,source_table,source_id,direction,status,created_at,payload_len,summary,meta_json) VALUES(?, 'events', ?, 'SYS',?,?,?,?,?)",session,source,status,e.Time.UnixMilli(),len(e.TX)+len(e.RX),projectionSummary(e.Detail),string(meta))
 return err
}
