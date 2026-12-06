package recorder

import (
 "os"
 "path/filepath"
 "testing"
 "time"
 "modbus-ai-studio/internal/modbus"
)

func TestLiveProjectionAndPrune(t *testing.T){
 r,err:=Open(filepath.Join(t.TempDir(),"packets.sqlite3"));if err!=nil{t.Fatal(err)}
 defer r.Close()
 sid,err:=r.StartSession(modbus.ModeTCP,"sim",1);if err!=nil{t.Fatal(err)}
 now:=time.Now()
 p:=modbus.Packet{Time:now,Mode:modbus.ModeTCP,Dir:modbus.DirRX,Status:modbus.StatusSuccess,RTT:5*time.Microsecond,Raw:[]byte{1,2,3}}
 if err:=r.insert([]item{{session:sid,p:p}});err!=nil{t.Fatal(err)}
 if err:=r.Log(sid,Event{Time:now,Kind:EventReadFail,Detail:"unique failure token",TX:[]byte{4}});err!=nil{t.Fatal(err)}
 var n int
 if err:=r.db.QueryRow("SELECT count(*) FROM live_events").Scan(&n);err!=nil||n!=2{t.Fatalf("live rows %d %v",n,err)}
 if err:=r.db.QueryRow("SELECT count(*) FROM live_events_fts WHERE live_events_fts MATCH 'unique'").Scan(&n);err!=nil||n!=1{t.Fatalf("fts %d %v",n,err)}
 if err:=r.db.QueryRow("SELECT count(*) FROM live_event_payloads WHERE raw_bytes=x'010203'").Scan(&n);err!=nil||n!=1{t.Fatalf("payload %d %v",n,err)}
 if err:=r.Prune(now.Add(time.Second));err!=nil{t.Fatal(err)}
 if err:=r.db.QueryRow("SELECT count(*) FROM live_events_fts WHERE live_events_fts MATCH 'unique'").Scan(&n);err!=nil||n!=0{t.Fatalf("stale FTS %d %v",n,err)}
 if err:=r.db.QueryRow("SELECT count(*) FROM live_event_payloads").Scan(&n);err!=nil||n!=0{t.Fatalf("stale payload %d %v",n,err)}
}

func TestCatalogSkipsUnpublishedCandidateAfterRestart(t *testing.T){
 root:=filepath.Join(t.TempDir(),"packets.sqlite3")
 r,err:=Open(root);if err!=nil{t.Fatal(err)}
 candidate,err:=r.reserveFile();if err!=nil{t.Fatal(err)}
 db,err:=openDatabase(candidate);if err!=nil{t.Fatal(err)};if err:=db.Close();err!=nil{t.Fatal(err)}
 if err:=r.Close();err!=nil{t.Fatal(err)}
 r,err=Open(root);if err!=nil{t.Fatal(err)};defer r.Close()
 if r.Path()!=root{t.Fatalf("unpublished candidate selected: %s",r.Path())}
 r.dbMu.Lock();err=r.rotateLocked();r.dbMu.Unlock();if err!=nil{t.Fatal(err)}
 if r.Path()==candidate||r.Path()==root{t.Fatal("rotation reused candidate")}
 db,err=r.openCatalog();if err!=nil{t.Fatal(err)};defer db.Close()
 var state string;var pending int
 if err:=db.QueryRow("SELECT state,checkpoint_pending FROM volumes WHERE name=?",filepath.Base(root)).Scan(&state,&pending);err!=nil||state!="PUBLISHED"||pending!=1{t.Fatalf("old state %s %d %v",state,pending,err)}
}

func TestVolumeCatalogRetainsRecoveryStateOnReopen(t *testing.T){
 root:=filepath.Join(t.TempDir(),"packets.sqlite3")
 r,err:=Open(root);if err!=nil{t.Fatal(err)}
 r.dbMu.Lock();err=r.rotateLocked();r.dbMu.Unlock();if err!=nil{t.Fatal(err)}
 active:=r.Path()
 if err:=r.Close();err!=nil{t.Fatal(err)}
 reopened,err:=Open(root);if err!=nil{t.Fatal(err)}
 if reopened.Path()!=active{t.Fatalf("reopened %s want %s",reopened.Path(),active)}
 states,err:=reopened.VolumeStates();if err!=nil{t.Fatal(err)}
 found:=false;for _,s:=range states{if s.Name==filepath.Base(root)&&s.CheckpointPending{found=true}}
 if !found{t.Fatal("pending state lost on restart")}
 if err:=reopened.Close();err!=nil{t.Fatal(err)}
 if err:=os.Remove(active);err!=nil{t.Fatal(err)}
 if unexpected,err:=Open(root);err==nil{unexpected.Close();t.Fatal("missing published volume silently ignored")}
}
