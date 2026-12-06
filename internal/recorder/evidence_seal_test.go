package recorder

import (
 "context"
 "errors"
 "path/filepath"
 "testing"
 "time"
 "modbus-ai-studio/internal/modbus"
)

func TestEvidenceSealBlocksPendingAndFutureWrites(t *testing.T){
 t.Setenv("MODBUS_LIVE_EVR","1")
 root:=filepath.Join(t.TempDir(),"packets.sqlite3")
 ctx:=context.Background()
 r,err:=Open(root);if err!=nil{t.Fatal(err)}
 id,err:=r.StartSession(modbus.ModeTCP,"sim",1);if err!=nil{t.Fatal(err)}
 at:=time.Now().Add(-time.Minute)
 if err:=r.Record(id,modbus.Packet{Time:at,Mode:modbus.ModeTCP,Dir:modbus.DirRX,Status:modbus.StatusSuccess,Raw:[]byte{1,2,3}});err!=nil{t.Fatal(err)}
 if err:=r.Close();err!=nil{t.Fatal(err)}
 s,err:=openEVRStore(root);if err!=nil{t.Fatal(err)};defer s.db.Close()
 if err:=s.scheduleFault(ctx,id,at);err!=nil{t.Fatal(err)}
 if _,err:=SealEvidenceStore(ctx,root);err==nil{t.Fatal("sealed with pending window")}
 if err:=s.finalizeFaults(ctx,time.Now());err!=nil{t.Fatal(err)}
 var name string
 if err:=s.db.QueryRow("SELECT name FROM frozen_fault_segments").Scan(&name);err!=nil{t.Fatal(err)}
 refs,err:=FrozenSegmentReferences(ctx,root,name);if err!=nil||refs!=1{t.Fatalf("refs %d %v",refs,err)}
 a,err:=SealEvidenceStore(ctx,root);if err!=nil||a.SegmentCount!=1{t.Fatalf("seal %+v %v",a,err)}
 b,err:=SealEvidenceStore(ctx,root);if err!=nil||a!=b{t.Fatalf("repeat %+v %v",b,err)}
 if err:=s.scheduleFault(ctx,id,time.Now());!errors.Is(err,ErrEvidenceSealed){t.Fatalf("schedule %v",err)}
 if err:=s.write(ctx,[]item{{session:id,evidenceUID:newEvidenceUID(),p:modbus.Packet{Time:at,Dir:modbus.DirRX,Raw:[]byte{1}}}});!errors.Is(err,ErrEvidenceSealed){t.Fatalf("write %v",err)}
 if reopened,err:=Open(root);err==nil{reopened.Close();t.Fatal("reopened sealed evidence")}
}
