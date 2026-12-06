package recorder

import (
 "context"
 "os"
 "path/filepath"
 "testing"
 "time"
 "modbus-ai-studio/internal/modbus"
)
func TestEvidenceSpaceAndPersistentHolds(t *testing.T){
 ctx:=context.Background();root:=filepath.Join(t.TempDir(),"packets.sqlite3")
 t.Setenv("MODBUS_LIVE_EVR","1")
 r,err:=Open(root);if err!=nil{t.Fatal(err)}
 id,err:=r.StartSession(modbus.ModeTCP,"sim",1);if err!=nil{t.Fatal(err)}
 if err:=r.Record(id,modbus.Packet{Time:time.Now(),Mode:modbus.ModeTCP,Dir:modbus.DirRX,Status:modbus.StatusSuccess,Raw:[]byte{1,2,3}});err!=nil{t.Fatal(err)}
 if err:=r.Close();err!=nil{t.Fatal(err)}
 if _,err:=SealEvidenceStore(ctx,root);err!=nil{t.Fatal(err)}
 plan,err:=PlanEvidenceSpace(ctx,root,1);if err!=nil||plan.ArchiveAllowed||plan.ByCategory["external_evidence"]<=0{t.Fatalf("budget %+v %v",plan,err)}
 t.Setenv("MODBUS_EVIDENCE_BUDGET_BYTES","1")
 if _,err:=RegisterSealedEvidenceArchive(ctx,root,root);err==nil{t.Fatal("budget not enforced")}
 t.Setenv("MODBUS_EVIDENCE_BUDGET_BYTES","")
 a,err:=RegisterSealedEvidenceArchive(ctx,root,root);if err!=nil{t.Fatal(err)}
 h,err:=HoldEvidenceArchive(ctx,root,a.UID,"DIAGNOSTIC");if err!=nil{t.Fatal(err)}
 entries,err:=PlanEvidenceRetention(ctx,root);if err!=nil||len(entries)!=1||entries[0].Reason!="ARCHIVE_REFERENCE_HOLD"{t.Fatalf("hold %+v %v",entries,err)}
 if err:=WithRegisteredEvidenceRead(ctx,root,a.UID,func(path string)error{
  list,err:=ListEvidenceArchiveHolds(ctx,root);if err!=nil{return err}
  if len(list)!=2{t.Fatalf("reader not pinned: %+v",list)}
  _,err=os.Stat(filepath.Join(path,"recorder.sqlite"));return err
 });err!=nil{t.Fatal(err)}
 list,err:=ListEvidenceArchiveHolds(ctx,root);if err!=nil||len(list)!=1||list[0].UID!=h.UID{t.Fatalf("holds %+v %v",list,err)}
 if err:=ReleaseEvidenceArchiveHold(ctx,root,h.UID);err!=nil{t.Fatal(err)}
 entries,err=PlanEvidenceRetention(ctx,root);if err!=nil||entries[0].Reason!="NEWEST_VERIFIED_10"{t.Fatalf("retention %+v %v",entries,err)}
}
