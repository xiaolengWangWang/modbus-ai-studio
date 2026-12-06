package recorder

import (
 "context"
 "database/sql"
 "encoding/json"
 "errors"
 "fmt"
 "os"
 "path/filepath"
 "strings"
 "time"
)

const DiagnosticMaxBytes=100000
const diagnosticSessionLimit=50
const diagnosticStatusSQL=`CASE WHEN status IN ('SUCCESS','TIMEOUT','EXCEPTION','CRC_ERROR','CONNECTION_ERROR','PARSE_ERROR','CANCELLED','LATE_RESPONSE','UNEXPECTED','NONSTANDARD','CONNECT_FAIL','READ_FAIL','DISCONNECT','SENT') THEN status ELSE 'OTHER' END`

type DiagnosticSession struct {
 ID int64 `json:"session_id,string"`
 Total int64 `json:"total_events"`
 Errors int64 `json:"error_events"`
 AverageRTT *float64 `json:"avg_rtt_us"`
 MaxRTT *int64 `json:"max_rtt_us"`
}
type DiagnosticGroup struct {
 Status string `json:"status"`
 Direction string `json:"direction"`
 Count int64 `json:"count"`
 FirstUTC string `json:"first_utc"`
 LastUTC string `json:"last_utc"`
}
type DiagnosticEvent struct {
 ID int64 `json:"event_id,string"`
 UTC string `json:"utc"`
 Direction string `json:"direction"`
 Status string `json:"status"`
 RTT *int64 `json:"rtt_us"`
 SameRequest bool `json:"same_request"`
}
type DiagnosticWindow struct {
 SessionID int64 `json:"session_id,string"`
 AnchorID int64 `json:"anchor_event_id,string"`
 Events []DiagnosticEvent `json:"events"`
 MissingBefore int `json:"missing_before"`
 MissingAfter int `json:"missing_after"`
 RequestPairMissing bool `json:"request_pair_missing"`
 RequestIDUnavailable bool `json:"request_id_unavailable"`
}
type DiagnosticPackage struct {
 FormatVersion int `json:"format_version"`
 Product string `json:"product_id"`
 VolumeID string `json:"volume_uid"`
 FromUTC string `json:"from_utc,omitempty"`
 ToUTC string `json:"to_utc,omitempty"`
 Total int64 `json:"total_events"`
 Errors int64 `json:"error_events"`
 SessionCount int64 `json:"session_count"`
 GroupCount int64 `json:"error_group_count"`
 Scope string `json:"scope"`
 MissingProjectionRows int64 `json:"missing_projection_rows"`
 Sessions []DiagnosticSession `json:"sessions"`
 Groups []DiagnosticGroup `json:"error_groups"`
 Windows []DiagnosticWindow `json:"fault_windows"`
 Truncated bool `json:"truncated"`
 RawIncluded bool `json:"raw_included"`
 DeviceAddressesIncluded bool `json:"device_addresses_included"`
 FreeTextIncluded bool `json:"free_text_included"`
}
func diagUTC(ms int64)string{return time.UnixMilli(ms).UTC().Format(time.RFC3339Nano)}
func safeDiagnosticIdentity(s string)bool{
 // The recorder generates random alphanumeric identities. Never export an
 // arbitrary externally supplied ID that could contain an address or secret.
 if len(s)<16||len(s)>64{return false}
 for _,c:=range s{if !(c>='A'&&c<='Z'||c>='a'&&c<='z'||c>='0'&&c<='9'){return false}}
 return true
}

// BuildDiagnosticPackage reads one volume in a consistent read transaction.
// It intentionally omits targets, configuration, summaries, raw bytes,
// request IDs and arbitrary metadata rather than guessing how to redact them.
func BuildDiagnosticPackage(ctx context.Context,path string)(DiagnosticPackage,error){
 v,err:=OpenEventVolume(path);if err!=nil{return DiagnosticPackage{},err};defer v.Close()
 return buildDiagnostic(ctx,v)
}
func buildDiagnostic(ctx context.Context,v *UnifiedVolume)(DiagnosticPackage,error){
 p:=DiagnosticPackage{FormatVersion:1,Product:"modbus",VolumeID:v.ID,Scope:"unified_events",Sessions:[]DiagnosticSession{},Groups:[]DiagnosticGroup{},Windows:[]DiagnosticWindow{}}
 if !safeDiagnosticIdentity(v.ID){return p,errors.New("invalid diagnostic volume identity")}
 ctx,cancel:=context.WithTimeout(ctx,15*time.Second);defer cancel()
 tx,err:=v.db.BeginTx(ctx,&sql.TxOptions{ReadOnly:true});if err!=nil{return p,err};defer tx.Rollback()
 table:="events"
 if v.live{table="live_events";p.Scope="compatibility_projection"}
 var lo,hi sql.NullInt64
 if err:=tx.QueryRowContext(ctx,"SELECT count(*),count(CASE WHEN status!='SUCCESS' THEN 1 END),min(created_at),max(created_at) FROM "+table).Scan(&p.Total,&p.Errors,&lo,&hi);err!=nil{return p,err}
 if lo.Valid{p.FromUTC=diagUTC(lo.Int64);p.ToUTC=diagUTC(hi.Int64)}
 if v.live{
  if err:=tx.QueryRowContext(ctx,"SELECT (SELECT count(*) FROM packets)+(SELECT count(*) FROM control_packets)+(SELECT count(*) FROM events)-(SELECT count(*) FROM live_events)").Scan(&p.MissingProjectionRows);err!=nil{return p,err}
  if p.MissingProjectionRows<0{return p,errors.New("inconsistent live projection")}
 }
 if err:=tx.QueryRowContext(ctx,"SELECT count(*) FROM sessions").Scan(&p.SessionCount);err!=nil{return p,err}
 rows,err:=tx.QueryContext(ctx,"SELECT s.id,count(e.id),count(CASE WHEN e.status!='SUCCESS' THEN 1 END),avg(CASE WHEN e.direction='RX' THEN e.rtt_us END),max(CASE WHEN e.direction='RX' THEN e.rtt_us END) FROM sessions s LEFT JOIN "+table+" e ON e.session_id=s.id GROUP BY s.id ORDER BY count(CASE WHEN e.status!='SUCCESS' THEN 1 END) DESC,s.id LIMIT ?",diagnosticSessionLimit)
 if err!=nil{return p,err}
 for rows.Next(){
  var s DiagnosticSession
  if err:=rows.Scan(&s.ID,&s.Total,&s.Errors,&s.AverageRTT,&s.MaxRTT);err!=nil{rows.Close();return p,err}
  p.Sessions=append(p.Sessions,s)
 }
 err=rows.Err();rows.Close();if err!=nil{return p,err}
 if p.SessionCount>int64(len(p.Sessions)){p.Truncated=true}
 groupSQL:="SELECT "+diagnosticStatusSQL+" AS category,direction,count(*) AS frequency,min(created_at),max(created_at) FROM "+table+" WHERE status!='SUCCESS' GROUP BY 1,2"
 if err:=tx.QueryRowContext(ctx,"SELECT count(*) FROM ("+groupSQL+")").Scan(&p.GroupCount);err!=nil{return p,err}
 rows,err=tx.QueryContext(ctx,groupSQL+" ORDER BY frequency DESC,category,direction LIMIT 20");if err!=nil{return p,err}
 for rows.Next(){
  var g DiagnosticGroup;var a,b int64
  if err:=rows.Scan(&g.Status,&g.Direction,&g.Count,&a,&b);err!=nil{rows.Close();return p,err}
  g.FirstUTC=diagUTC(a);g.LastUTC=diagUTC(b);p.Groups=append(p.Groups,g)
 }
 err=rows.Err();rows.Close();if err!=nil{return p,err}
 if p.GroupCount>int64(len(p.Groups)){p.Truncated=true}
 type anchor struct{id,sid,ms int64;request string;direction,status string;rtt *int64}
 var anchors []anchor
 rows,err=tx.QueryContext(ctx,"SELECT id,session_id,created_at,request_id,direction,"+diagnosticStatusSQL+",rtt_us FROM "+table+" WHERE status!='SUCCESS' ORDER BY created_at DESC,id DESC LIMIT 10")
 if err!=nil{return p,err}
 for rows.Next(){
  var a anchor
  if err:=rows.Scan(&a.id,&a.sid,&a.ms,&a.request,&a.direction,&a.status,&a.rtt);err!=nil{rows.Close();return p,err}
  anchors=append(anchors,a)
 }
 err=rows.Err();rows.Close();if err!=nil{return p,err}
 if p.Errors>int64(len(anchors)){p.Truncated=true}
 for _,a:=range anchors{
  win:=DiagnosticWindow{SessionID:a.sid,AnchorID:a.id,RequestIDUnavailable:a.request==""||a.request==":0"}
  paired:=false
  // Prefer matching request on each chronological side; keep the selected
  // evidence in chronological order. No raw request identifier is emitted.
  for _,before:=range []bool{true,false}{
   op,order:="<","DESC";if !before{op,order=">","ASC"}
   q:="SELECT id,created_at,direction,"+diagnosticStatusSQL+",rtt_us,CASE WHEN request_id=? AND ?!='' AND ?!=':0' THEN 1 ELSE 0 END AS same_request FROM "+table+" WHERE session_id=? AND (created_at"+op+"? OR (created_at=? AND id"+op+"?)) ORDER BY same_request DESC,created_at "+order+",id "+order+" LIMIT 5"
   rr,err:=tx.QueryContext(ctx,q,a.request,a.request,a.request,a.sid,a.ms,a.ms,a.id);if err!=nil{return p,err}
   type timed struct{e DiagnosticEvent;ms int64}
   var side []timed
   for rr.Next(){
    var x timed
    if err:=rr.Scan(&x.e.ID,&x.ms,&x.e.Direction,&x.e.Status,&x.e.RTT,&x.e.SameRequest);err!=nil{rr.Close();return p,err}
    x.e.UTC=diagUTC(x.ms)
    if x.e.SameRequest&&((a.direction=="RX"&&x.e.Direction=="TX")||(a.direction=="TX"&&x.e.Direction=="RX")){paired=true}
    side=append(side,x)
   }
   err=rr.Err();rr.Close();if err!=nil{return p,err}
   // At most five items: simple stable insertion sort avoids comparing UTC text.
   for i:=1;i<len(side);i++{for j:=i;j>0&&(side[j].ms<side[j-1].ms||side[j].ms==side[j-1].ms&&side[j].e.ID<side[j-1].e.ID);j--{side[j],side[j-1]=side[j-1],side[j]}}
   for _,x:=range side{win.Events=append(win.Events,x.e)}
   if before{
    win.MissingBefore=5-len(side)
    win.Events=append(win.Events,DiagnosticEvent{ID:a.id,UTC:diagUTC(a.ms),Direction:a.direction,Status:a.status,RTT:a.rtt,SameRequest:!win.RequestIDUnavailable})
   }else{win.MissingAfter=5-len(side)}
  }
  win.RequestPairMissing=(a.direction=="RX"||a.direction=="TX")&&!paired
  p.Windows=append(p.Windows,win)
 }
 if err:=tx.Commit();err!=nil{return p,err}
 return p,nil
}

// ExportDiagnosticPackage publishes a bounded UTF-8 JSON file locally, without
// overwriting any existing path. No network requests are made.
func ExportDiagnosticPackage(ctx context.Context,source,destination string)error{
 if !strings.HasSuffix(destination,".ai.json"){return errors.New("diagnostic destination must end in .ai.json")}
 if err:=archiveNoDestination(destination);err!=nil{return err}
 p,err:=BuildDiagnosticPackage(ctx,source);if err!=nil{return err}
 data,err:=marshalDiagnostic(p);if err!=nil{return err}
 f,err:=os.CreateTemp(filepath.Dir(destination),".diagnostic-*.tmp");if err!=nil{return err}
 name:=f.Name();defer os.Remove(name)
 _,err=f.Write(data);err=errors.Join(err,f.Sync(),f.Close());if err!=nil{return err}
 if err:=ctx.Err();err!=nil{return err}
 return os.Link(name,destination)
}
func marshalDiagnostic(p DiagnosticPackage)([]byte,error){
 for{
  data,err:=json.MarshalIndent(p,"","  ");if err!=nil{return nil,err}
  data=append(data,'\n')
  if len(data)<=DiagnosticMaxBytes{return data,nil}
  p.Truncated=true
  if len(p.Windows)>0{p.Windows=p.Windows[:len(p.Windows)-1];continue}
  if len(p.Sessions)>0{p.Sessions=p.Sessions[:len(p.Sessions)-1];continue}
  return nil,fmt.Errorf("diagnostic statistics exceed %d bytes",DiagnosticMaxBytes)
 }
}
