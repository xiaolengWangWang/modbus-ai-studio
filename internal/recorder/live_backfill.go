package recorder

import (
 "context"
 "crypto/rand"
 "database/sql"
 "errors"
 "fmt"
 "os"
 "time"

 "modbus-ai-studio/internal/modbus"
)

const liveCursorMigration=2026120602

// Rotate the cursor identity once: the previous rowid allocator could reuse
// deleted IDs, so old cursors cannot safely survive this migration.
func migrateLiveCursor(ctx context.Context,conn *sql.Conn)error{
 res,err:=conn.ExecContext(ctx,"INSERT OR IGNORE INTO schema_migrations(version,applied_at) VALUES(?,?)",liveCursorMigration,time.Now().UnixMilli())
 if err!=nil{return err}
 n,err:=res.RowsAffected();if err!=nil{return err}
 if n==0{return nil}
 if _,err:=conn.ExecContext(ctx,"INSERT INTO live_event_sequence(singleton,highwater) SELECT 1,coalesce(max(id),0) FROM live_events");err!=nil{return err}
 if _,err:=conn.ExecContext(ctx,"UPDATE live_volume_identity SET id=? WHERE singleton=1",rand.Text());err!=nil{return err}
 // Preserve the status/error suffix of summaries from earlier releases.
 _,err=conn.ExecContext(ctx,`UPDATE live_events SET summary=printf('FC%02X',json_extract(meta_json,'$.function'))||substr(summary,instr(summary,' ')) WHERE source_table IN ('packets','control_packets') AND json_valid(meta_json) AND json_type(meta_json,'$.function')='integer' AND instr(summary,' ')>0`)
 return err
}

// BackfillVolume is an explicit local maintenance operation on an existing
// legacy volume. Stop older writers first. It adds at most limit projections
// in one transaction and never deletes original rows. Repeat until zero.
// A full volume fails without committing partial projections.
func BackfillVolume(ctx context.Context,path string,limit int)(int,error){
 if limit<1||limit>500{return 0,errors.New("backfill limit must be 1..500")}
 info,err:=os.Lstat(path);if err!=nil{return 0,err}
 if !info.Mode().IsRegular()||info.Size()==0{return 0,errors.New("existing nonempty regular database required")}
 // Reject unrelated or already-unified databases before opening a writer.
 source,err:=readDatabase(path);if err!=nil{return 0,err}
 var legacy int
 err=source.QueryRowContext(ctx,"SELECT count(*) FROM sqlite_master WHERE type='table' AND name IN ('packets','sessions','events')").Scan(&legacy)
 if err==nil&&legacy==3{
  cols,e:=databaseColumns(source,"events");err=e
  if !cols["kind"]||!cols["detail"]{legacy=0}
 }
 closeErr:=source.Close()
 if err!=nil{return 0,err};if closeErr!=nil{return 0,closeErr}
 if legacy!=3{return 0,errors.New("not a legacy Modbus recorder database")}
 db,err:=openDatabase(path);if err!=nil{return 0,err};defer db.Close()
 tx,err:=db.BeginTx(ctx,nil);if err!=nil{return 0,err};defer tx.Rollback()
 // Obtain a write lock before selecting missing source rows.
 if _,err:=tx.ExecContext(ctx,"UPDATE live_event_sequence SET highwater=highwater WHERE singleton=1");err!=nil{return 0,err}
 proj,err:=prepareLiveProjection(tx);if err!=nil{return 0,err};defer proj.close()
 done:=0
 const backfillBudget=16<<20
 used:=0
 for _,table:=range []string{"packets","control_packets"}{
  if done==limit||used>=backfillBudget{break}
  group:="''";if table=="control_packets"{group="p.control_group"}
  rows,err:=tx.QueryContext(ctx,"SELECT p.id,p.session_id,p.time,p.request_id,p.direction,p.protocol,p.slave,p.tx_id,p.function,p.address,p.count,p.raw,p.status,p.rtt_us,p.error,p.connection_id,p.raw_codec,"+group+" FROM "+table+" p WHERE NOT EXISTS(SELECT 1 FROM live_events e WHERE e.source_table=? AND e.source_id=p.id) ORDER BY p.id LIMIT ?",table,limit-done)
  if err!=nil{return 0,err}
  type packetRow struct {id,sid int64;p modbus.Packet}
  var batch []packetRow
  for rows.Next(){
   var x packetRow;var us,rtt int64;var codec int;var msg sql.NullString
   p:=&x.p
   // Scan includes the control group column.
   if err:=rows.Scan(&x.id,&x.sid,&us,&p.RequestID,&p.Dir,&p.Mode,&p.Slave,&p.TxID,&p.Function,&p.Address,&p.Count,&p.Raw,&p.Status,&rtt,&msg,&p.ConnectionID,&codec,&p.ControlGroup);err!=nil{rows.Close();return 0,err}
   p.Time=time.UnixMicro(us);p.RTT=time.Duration(rtt)*time.Microsecond
   if msg.Valid{p.Err=errors.New(msg.String)}
   raw,err:=decodePacket(*p,codec);if err!=nil{rows.Close();return 0,err};p.Raw=raw
   batch=append(batch,x)
   used+=len(p.Raw)+len(msg.String)+256
   if used>=backfillBudget{break}
  }
  err=rows.Err();rows.Close();if err!=nil{return 0,err}
  for _,x:=range batch{if err:=ctx.Err();err!=nil{return 0,err};if err:=proj.packetFrom(table,x.sid,x.id,x.p);err!=nil{return 0,err};done++}
  if err:=proj.flush();err!=nil{return 0,err}
 }
 if done<limit&&used<backfillBudget{
  rows,err:=tx.QueryContext(ctx,"SELECT p.id,p.session_id,p.time,p.kind,p.detail,p.window,p.analysis,p.tx,p.rx,p.data_codec FROM events p WHERE NOT EXISTS(SELECT 1 FROM live_events e WHERE e.source_table='events' AND e.source_id=p.id) ORDER BY p.id LIMIT ?",limit-done)
  if err!=nil{return 0,err}
  type logRow struct{id,sid int64;e Event}
  var batch []logRow
  for rows.Next(){
   var x logRow;var ms int64;var stored storedEvent
   if err:=rows.Scan(&x.id,&x.sid,&ms,&x.e.Kind,&stored.detail,&x.e.Window,&stored.analysis,&stored.tx,&stored.rx,&stored.codec);err!=nil{rows.Close();return 0,err}
   x.e.Time=time.UnixMilli(ms)
   if err:=restoreEvent(&x.e,stored);err!=nil{rows.Close();return 0,err}
   batch=append(batch,x)
   used+=len(x.e.Detail)+len(x.e.Analysis)+len(x.e.TX)+len(x.e.RX)+256
   if used>=backfillBudget{break}
  }
  err=rows.Err();rows.Close();if err!=nil{return 0,err}
  for _,x:=range batch{if err:=ctx.Err();err!=nil{return 0,err};if err:=projectLog(tx,x.sid,x.id,x.e);err!=nil{return 0,err};done++}
 }
 if err:=tx.Commit();err!=nil{return 0,fmt.Errorf("%w: %v",ErrCommitOutcomeUnknown,err)}
 return done,nil
}
