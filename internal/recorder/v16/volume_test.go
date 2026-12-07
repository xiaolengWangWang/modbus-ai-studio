package v16

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
	"database/sql"
)

func TestVolumeRotationAndLegacyIsolation(t *testing.T){
	ctx:=context.Background();dir:=t.TempDir()
	legacy:=filepath.Join(dir,"packets.sqlite3")
	if err:=os.WriteFile(legacy,[]byte("untouched"),0600);err!=nil{t.Fatal(err)}
	now:=time.Date(2026,12,7,12,0,0,0,time.UTC)
	w,err:=openVolumeWriter(ctx,dir,ProfileDesktop,MaxVolumeBytes,func()time.Time{return now});if err!=nil{t.Fatal(err)}
	defer w.Close()
	first:=w.Path();session:=Session{UID:"rotate",StartedAt:1}
	if err:=w.AppendBatch(ctx,session,[]Event{{Direction:"TX",CreatedAt:2}});err!=nil{t.Fatal(err)}
	now=now.Add(24*time.Hour)
	if err:=w.AppendBatch(ctx,session,[]Event{{Direction:"RX",CreatedAt:3}});err!=nil{t.Fatal(err)}
	if first==w.Path(){t.Fatal("daily rotation missing")}
	if err:=w.Close();err!=nil{t.Fatal(err)}
	files,err:=VolumeFiles(dir);if err!=nil||len(files)!=2{t.Fatalf("files %v %v",files,err)}
	for _,p:=range files{
		db,err:=sql.Open(driverName,readDSN(p));if err!=nil{t.Fatal(err)}
		var n int;err=db.QueryRow("SELECT COUNT(*) FROM events").Scan(&n);db.Close()
		if err!=nil||n!=1{t.Fatalf("events %d %v",n,err)}
		info,err:=os.Stat(p);if err!=nil||info.Size()>MaxVolumeBytes{t.Fatalf("size cap %v %v",info,err)}
	}
	b,err:=os.ReadFile(legacy);if err!=nil||string(b)!="untouched"{t.Fatal("legacy changed")}
}
