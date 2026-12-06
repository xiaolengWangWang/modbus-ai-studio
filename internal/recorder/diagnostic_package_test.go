package recorder

import (
 "context"
 "encoding/json"
 "os"
 "path/filepath"
 "strings"
 "testing"
 "time"
 "modbus-ai-studio/internal/modbus"
)

func TestDiagnosticFullCountsPrivacyAndWindows(t *testing.T){
 ctx:=context.Background();dir:=t.TempDir();path:=filepath.Join(dir,"packets.sqlite3")
 r,err:=Open(path);if err!=nil{t.Fatal(err)};defer r.Close()
 id,err:=r.StartSession(modbus.ModeTCP,"192.0.2.123:502 SECRET_TOKEN",1);if err!=nil{t.Fatal(err)}
 other,err:=r.StartSession(modbus.ModeTCP,"PRIVATE_OTHER",2);if err!=nil{t.Fatal(err)}
 at:=time.Now()
 if err:=r.insert([]item{{session:id,p:modbus.Packet{Time:at,RequestID:99,Mode:modbus.ModeTCP,Dir:modbus.DirTX,Function:3,Status:modbus.StatusSent,Raw:[]byte("SECRET_RAW")}}});err!=nil{t.Fatal(err)}
 if err:=r.insert([]item{{session:id,p:modbus.Packet{Time:at.Add(time.Millisecond),RequestID:99,Mode:modbus.ModeTCP,Dir:modbus.DirRX,Function:3,Status:modbus.StatusTimeout}}});err!=nil{t.Fatal(err)}
 for i:=0;i<510;i++{
  if err:=r.Log(id,Event{Time:at.Add(time.Duration(i+2)*time.Millisecond),Kind:EventReadFail,Detail:"SECRET_FREE_TEXT",TX:[]byte("SECRET_RAW")});err!=nil{t.Fatal(err)}
 }
 if err:=r.Log(other,Event{Time:at,Kind:EventReadFail,Detail:"PRIVATE_OTHER"});err!=nil{t.Fatal(err)}
 p,err:=BuildDiagnosticPackage(ctx,path);if err!=nil{t.Fatal(err)}
 if p.Total!=513||p.Errors!=512||p.SessionCount!=2||len(p.Windows)!=10||p.Groups[0].Count!=511||!p.Truncated{t.Fatalf("unexpected statistics %+v",p)}
 for _,w:=range p.Windows{
  if w.SessionID!=id||len(w.Events)>11{t.Fatalf("window %+v",w)}
 }
 dest:=filepath.Join(dir,"result.ai.json")
 if err:=ExportDiagnosticPackage(ctx,path,dest);err!=nil{t.Fatal(err)}
 data,err:=os.ReadFile(dest);if err!=nil{t.Fatal(err)}
 if len(data)>DiagnosticMaxBytes||!json.Valid(data){t.Fatal("invalid diagnostic size or JSON")}
 for _,secret:=range []string{"192.0.2.123","SECRET_TOKEN","SECRET_RAW","SECRET_FREE_TEXT","PRIVATE_OTHER"}{
  if strings.Contains(string(data),secret){t.Fatalf("diagnostic leaked %s",secret)}
 }
 if err:=ExportDiagnosticPackage(ctx,path,dest);err==nil{t.Fatal("overwrote diagnostic")}
}
func TestDiagnosticRequestPairEvidence(t *testing.T){
 r,err:=Open(filepath.Join(t.TempDir(),"packets.sqlite3"));if err!=nil{t.Fatal(err)};defer r.Close()
 id,err:=r.StartSession(modbus.ModeTCP,"local",1);if err!=nil{t.Fatal(err)}
 at:=time.Now()
 batch:=[]item{{session:id,p:modbus.Packet{Time:at,RequestID:7,Mode:modbus.ModeTCP,Dir:modbus.DirTX,Status:modbus.StatusSent,Function:3}},{session:id,p:modbus.Packet{Time:at.Add(time.Millisecond),RequestID:7,Mode:modbus.ModeTCP,Dir:modbus.DirRX,Status:modbus.StatusTimeout,Function:3}}}
 if err:=r.insert(batch);err!=nil{t.Fatal(err)}
 p,err:=BuildDiagnosticPackage(context.Background(),r.Path());if err!=nil{t.Fatal(err)}
 if len(p.Windows)!=1||p.Windows[0].RequestPairMissing||len(p.Windows[0].Events)!=2||!p.Windows[0].Events[0].SameRequest{t.Fatalf("pair %+v",p.Windows)}
}
