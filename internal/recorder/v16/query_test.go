package v16

import (
	"context"
	"testing"
	"time"
)

func TestCrossVolumeCursorEqualTimestamps(t *testing.T){
	ctx:=context.Background();dir:=t.TempDir()
	now:=time.Date(2026,12,7,0,0,0,0,time.UTC)
	w,err:=openVolumeWriter(ctx,dir,ProfileDesktop,MaxVolumeBytes,func()time.Time{return now});if err!=nil{t.Fatal(err)}
	defer w.Close()
	s:=Session{UID:"cross",StartedAt:1}
	for i:=0;i<3;i++{
		if err:=w.AppendBatch(ctx,s,[]Event{{Direction:"TX",CreatedAt:123,Raw:[]byte{1}},{Direction:"RX",CreatedAt:123,Raw:[]byte{2}}});err!=nil{t.Fatal(err)}
		now=now.Add(24*time.Hour)
	}
	if err:=w.Close();err!=nil{t.Fatal(err)}
	f:=VolumeFilter{SessionUID:"cross",Limit:2}
	seen:=map[VolumeCursor]bool{}
	for {
		rows,err:=QueryVolumes(ctx,dir,f);if err!=nil{t.Fatal(err)}
		if len(rows)==0{break}
		for _,row:=range rows{
			if seen[row.VolumeCursor]||row.PayloadLen!=1{t.Fatalf("duplicate or invalid event %+v",row)}
			seen[row.VolumeCursor]=true
		}
		cursor:=rows[len(rows)-1].VolumeCursor;f.Before=&cursor
	}
	if len(seen)!=6{t.Fatalf("expected six records, got %d",len(seen))}
}
