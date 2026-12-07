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

func TestNetworkPreparedSegmentsPreserveAssociation(t *testing.T) {
	ctx := context.Background()
	s, err := openEVRStore(filepath.Join(t.TempDir(), "packets.sqlite3"))
	if err != nil { t.Fatal(err) }
	defer s.db.Close()
	// Cover full SQL chunks, remainder rows, two independent preparations,
	// and a final single-segment group.
	batch := make([]item, 2*evrSegmentLimit+networkIndexChunk+3)
	for i := range batch {
		direction := "RX"
		if i%2 == 0 { direction = "TX" }
		batch[i] = item{
			session: int64(1+i%3),
			evidenceUID: newEvidenceUID(),
			capture: &queuedCapture{"fixture-"+direction, transport.CaptureRecord{
				Time: time.Unix(1700000000, int64(i)), Layer:"NETWORK", Direction:direction,
				LinkType:1, OriginalLength:3, Raw:[]byte{byte(i),byte(i>>8),3},
			}},
		}
	}
	if err := s.writeNetwork(ctx,batch); err != nil { t.Fatal(err) }
	for i,it := range batch {
		var session,ts int64
		var seq,rawLen int
		var connection,direction string
		err := s.db.QueryRow("SELECT session_id,connection_id,direction,seq,captured_len,timestamp_ns FROM network_packets WHERE capture_uid=?",it.evidenceUID.String()).Scan(&session,&connection,&direction,&seq,&rawLen,&ts)
		if err != nil || session!=it.session || connection!=it.capture.connection || direction!=it.capture.record.Direction || seq!=i%evrSegmentLimit+1 || rawLen!=3 || ts!=it.capture.record.Time.UnixNano() {
			t.Fatalf("association mismatch at %d: %d %s %s %d %d %d %v",i,session,connection,direction,seq,rawLen,ts,err)
		}
	}
	var count int
	if err := s.db.QueryRow("SELECT count(*) FROM network_packets").Scan(&count); err != nil || count!=len(batch) { t.Fatalf("count %d %v",count,err) }
	if _,err := s.recover(ctx); err != nil { t.Fatal(err) }
	if err := s.db.QueryRow("SELECT count(*) FROM evr_integrity_issues").Scan(&count); err != nil || count!=0 { t.Fatalf("integrity issues %d %v",count,err) }
}
