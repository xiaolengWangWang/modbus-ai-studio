package v16

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestVolumeQueriesIgnoreUnpublishedCandidates(t *testing.T){
	ctx:=context.Background()
	dir:=t.TempDir()
	w,err:=OpenVolumeWriter(ctx,dir,ProfileDesktop);if err!=nil{t.Fatal(err)}
	defer w.Close()
	if err:=w.AppendBatch(ctx,Session{UID:"published",StartedAt:1},[]Event{{Direction:"RX",CreatedAt:2}});err!=nil{t.Fatal(err)}
	empty:=filepath.Join(dir,"modbus-v1600-20261207-empty.sqlite3")
	if err:=os.WriteFile(empty,nil,0600);err!=nil{t.Fatal(err)}
	candidate:=filepath.Join(dir,"modbus-v1600-20261207-candidate.sqlite3")
	store,err:=OpenUnifiedDB(ctx,candidate,ProfileDesktop);if err!=nil{t.Fatal(err)}
	defer store.Close()
	files,err:=VolumeFiles(dir);if err!=nil||len(files)!=1{t.Fatalf("files %v %v",files,err)}
	rows,err:=QueryVolumes(ctx,dir,VolumeFilter{});if err!=nil||len(rows)!=1{t.Fatalf("query %v %v",rows,err)}
	if err:=publishVolume(candidate);err!=nil{t.Fatal(err)}
	files,err=VolumeFiles(dir);if err!=nil||len(files)!=2{t.Fatalf("publication %v %v",files,err)}
	if info,err:=os.Stat(empty);err!=nil||info.Size()!=0{t.Fatal("candidate was modified")}
}
