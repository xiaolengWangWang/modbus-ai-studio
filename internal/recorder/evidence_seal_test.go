package recorder

import (
 "context"
 "errors"
 "os"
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

func TestSealedEvidenceDoesNotImportNewOrphan(t *testing.T){
 ctx:=context.Background()
 root:=filepath.Join(t.TempDir(),"packets.sqlite3")
 s,err:=openEVRStore(root);if err!=nil{t.Fatal(err)};defer s.db.Close()
 if _,err:=SealEvidenceStore(ctx,root);err!=nil{t.Fatal(err)}
 file,batch,capture:=newEvidenceUID(),newEvidenceUID(),newEvidenceUID()
 path:=filepath.Join(s.dir,file.String()+".mbraw")
 f,err:=os.Create(path);if err!=nil{t.Fatal(err)}
 if err:=writeEvidenceBytes(f,evrHeader(s.volume,file,123));err!=nil{t.Fatal(err)}
 if err:=evrWriteRecord(f,batch,capture,1,456,2,[]byte{1});err!=nil{t.Fatal(err)}
 if err:=f.Sync();err!=nil{t.Fatal(err)};if err:=f.Close();err!=nil{t.Fatal(err)}
 for range 2{
  report,err:=s.recover(ctx);if err!=nil||report.Recovered!=0||report.Quarantined!=1{t.Fatalf("report %+v %v",report,err)}
 }
 var count int
 if err:=s.db.QueryRow("SELECT count(*) FROM evr_records").Scan(&count);err!=nil||count!=0{t.Fatalf("records %d %v",count,err)}
 if err:=s.db.QueryRow("SELECT count(*) FROM evr_integrity_issues WHERE reason='SEALED_ORPHAN'").Scan(&count);err!=nil||count!=1{t.Fatalf("issues %d %v",count,err)}
 if _,err:=os.Stat(path);err!=nil{t.Fatal(err)}
}
