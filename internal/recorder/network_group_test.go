package recorder

import (
 "context"
 "path/filepath"
 "testing"
 "time"
 "modbus-ai-studio/internal/transport"
)
func TestNetworkGroupCommitPreservesSegmentLimit(t *testing.T){
 ctx:=context.Background()
 s,err:=openEVRStore(filepath.Join(t.TempDir(),"packets.sqlite3"));if err!=nil{t.Fatal(err)};defer s.db.Close()
 batch:=make([]item,networkGroupLimit)
 for i:=range batch{batch[i]=item{session:1,evidenceUID:newEvidenceUID(),capture:&queuedCapture{"fixture",transport.CaptureRecord{Time:time.Now(),Layer:"NETWORK",LinkType:1,OriginalLength:3,Raw:[]byte{1,2,3}}}}}
 before:=s.commitCount.Load()
 if err:=s.writeNetwork(ctx,batch);err!=nil{t.Fatal(err)}
 if s.commitCount.Load()-before!=1{t.Fatal("expected one network group commit")}
 var count,largest int
 if err:=s.db.QueryRow("SELECT count(*),max(packet_count) FROM network_files").Scan(&count,&largest);err!=nil||count!=networkGroupLimit/evrSegmentLimit||largest!=evrSegmentLimit{t.Fatalf("segments %d largest %d %v",count,largest,err)}
 if err:=s.db.QueryRow("SELECT count(*) FROM network_packets").Scan(&count);err!=nil||count!=len(batch){t.Fatalf("packets %d %v",count,err)}
 if err:=s.writeNetwork(ctx,append(batch,batch[0]));err==nil{t.Fatal("accepted group above network limit")}
 if s.commitCount.Load()-before!=1{t.Fatal("oversized group started a commit")}
 if _,err:=s.recover(ctx);err!=nil{t.Fatal(err)}
 if err:=s.db.QueryRow("SELECT count(*) FROM evr_integrity_issues").Scan(&count);err!=nil||count!=0{t.Fatalf("issues %d %v",count,err)}
}
func TestNetworkGroupFailureRollsBackAllIndexes(t *testing.T){
 ctx:=context.Background()
 s,err:=openEVRStore(filepath.Join(t.TempDir(),"packets.sqlite3"));if err!=nil{t.Fatal(err)};defer s.db.Close()
 batch:=make([]item,501)
 for i:=range batch{batch[i]=item{session:1,evidenceUID:newEvidenceUID(),capture:&queuedCapture{"fixture",transport.CaptureRecord{Time:time.Now(),Layer:"NETWORK",LinkType:1,OriginalLength:1,Raw:[]byte{1}}}}}
 batch[500].evidenceUID=batch[0].evidenceUID
 if err:=s.writeNetwork(ctx,batch);err==nil{t.Fatal("expected duplicate UID failure")}
 var n int
 if err:=s.db.QueryRow("SELECT count(*) FROM network_files").Scan(&n);err!=nil||n!=0{t.Fatalf("committed prefix %d %v",n,err)}
 files,err:=filepath.Glob(filepath.Join(s.dir,"*.pcapng"));if err!=nil||len(files)!=2{t.Fatalf("original files %v %v",files,err)}
}
func TestGroupFillDoesNotWaitForNewArrivals(t *testing.T){
 if canFillEvidenceGroup(0,networkGroupLimit,networkGroupLimit)||canFillEvidenceGroup(500,networkGroupLimit-501,networkGroupLimit)||!canFillEvidenceGroup(500,networkGroupLimit-500,networkGroupLimit)||canFillEvidenceGroup(networkGroupLimit,1,networkGroupLimit)||canFillEvidenceGroup(1500,1499,evrGroupLimit)||!canFillEvidenceGroup(1500,1500,evrGroupLimit){t.Fatal("unexpected group fill decision")}
}
