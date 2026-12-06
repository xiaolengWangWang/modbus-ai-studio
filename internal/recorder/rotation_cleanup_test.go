package recorder

import (
 "path/filepath"
 "testing"
 "modbus-ai-studio/internal/modbus"
)
func TestDetachedRotationCleanupBoundedAndDrained(t *testing.T){
 r,err:=Open(filepath.Join(t.TempDir(),"packets.sqlite3"));if err!=nil{t.Fatal(err)}
 defer r.Close()
 if _,err:=r.StartSession(modbus.ModeTCP,"fixture",1);err!=nil{t.Fatal(err)}
 original:=r.Path()
 r.dbMu.Lock()
 err=r.rotateLocked()
 pending:=r.rotationPending
 r.dbMu.Unlock()
 if err!=nil{t.Fatal(err)}
 if pending==nil||r.Path()==original{t.Fatal("rotation did not publish detached cleanup")}
 r.dbMu.Lock()
 err=r.rotateLocked()
 next:=r.rotationPending
 r.dbMu.Unlock()
 if err!=nil{t.Fatal(err)}
 if next==nil||next==pending{t.Fatal("prior cleanup not collected")}
 if err:=r.Close();err!=nil{t.Fatal(err)}
 if r.rotationPending!=nil||r.rotationCount.Load()!=2{t.Fatal("cleanup not drained")}
 states,err:=r.VolumeStates();if err!=nil{t.Fatal(err)}
 count:=0
 for _,s:=range states{if s.CheckpointPending{count++}}
 if count!=2{t.Fatalf("checkpoint pending roster %d",count)}
}
