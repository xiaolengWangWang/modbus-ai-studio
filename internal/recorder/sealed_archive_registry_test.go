package recorder

import (
 "context"
 "os"
 "path/filepath"
 "testing"
 "time"
 "modbus-ai-studio/internal/modbus"
)
func TestRegisterSealedArchiveAndRetentionFailClosed(t *testing.T){
 t.Setenv("MODBUS_LIVE_EVR","1")
 ctx:=context.Background();root:=filepath.Join(t.TempDir(),"packets.sqlite3")
 r,err:=Open(root);if err!=nil{t.Fatal(err)}
 sid,err:=r.StartSession(modbus.ModeTCP,"sim",1);if err!=nil{t.Fatal(err)}
 if err:=r.Record(sid,modbus.Packet{Time:time.Now(),Mode:modbus.ModeTCP,Dir:modbus.DirRX,Status:modbus.StatusSuccess,Raw:[]byte{1,2,3}});err!=nil{t.Fatal(err)}
 if err:=r.Close();err!=nil{t.Fatal(err)}
 if _,err:=RegisterSealedEvidenceArchive(ctx,root,root);err==nil{t.Fatal("registered unsealed evidence")}
 if _,err:=SealEvidenceStore(ctx,root);err!=nil{t.Fatal(err)}
 a,err:=RegisterSealedEvidenceArchive(ctx,root,root);if err!=nil{t.Fatal(err)}
 if a.Status!="VERIFIED"||a.Seal.SegmentCount!=1{t.Fatalf("archive %+v",a)}
 db,err:=r.openCatalog();if err!=nil{t.Fatal(err)};defer db.Close()
 var n int
 if err:=db.QueryRow("SELECT count(*) FROM sealed_evidence_archive_items WHERE archive_uid=?",a.UID).Scan(&n);err!=nil||n!=3{t.Fatalf("items %d %v",n,err)}
 p,err:=PlanEvidenceRetention(ctx,root);if err!=nil||len(p)!=1||p[0].Decision!="KEEP"{t.Fatalf("plan %+v %v",p,err)}
 // A missing archive invalidates the plan rather than making source deletion eligible.
 path:=filepath.Join(sealedArchiveDir(root),a.RelativePath)
 if err:=os.Rename(path,path+".missing");err!=nil{t.Fatal(err)}
 if _,err:=PlanEvidenceRetention(ctx,root);err==nil{t.Fatal("missing archive accepted")}
 if _,err:=os.Stat(root);err!=nil{t.Fatal(err)}
}
