package recorder

import (
 "context"
 "path/filepath"
 "testing"
 "time"
 "modbus-ai-studio/internal/modbus"
)

func TestMultiVolumeSearchStableTimeCursor(t *testing.T){
 ctx:=context.Background();dir:=t.TempDir()
 paths:=[]string{filepath.Join(dir,"a.sqlite3"),filepath.Join(dir,"b.sqlite3")}
 var rs []*Recorder;var ids []int64
 for _,p:=range paths{
  r,err:=Open(p);if err!=nil{t.Fatal(err)};defer r.Close()
  id,err:=r.StartSession(modbus.ModeTCP,"sim",1);if err!=nil{t.Fatal(err)}
  rs=append(rs,r);ids=append(ids,id)
 }
 at:=time.Now()
 for i,r:=range rs{
  for j:=0;j<3;j++{
   if err:=r.Log(ids[i],Event{Time:at.Add(time.Duration(j)*time.Second),Kind:EventReadFail,Detail:"shared timeout"});err!=nil{t.Fatal(err)}
  }
 }
 f:=UnifiedFilter{Limit:2}
 p,err:=SearchEventVolumes(ctx,paths,f,"timeout",nil)
 if err!=nil||len(p.Events)!=2||p.Next==nil{t.Fatalf("first page %+v %v",p,err)}
 if p.Events[0].CreatedAt!=p.Events[1].CreatedAt||p.Events[0].VolumeID<=p.Events[1].VolumeID{t.Fatal("tie ordering")}
 if err:=rs[0].Log(ids[0],Event{Time:at.Add(-time.Second),Kind:EventReadFail,Detail:"late timeout"});err!=nil{t.Fatal(err)}
 if _,err:=SearchEventVolumes(ctx,paths,f,"different",p.Next);err==nil{t.Fatal("changed filter accepted")}
 if _,err:=SearchEventVolumes(ctx,paths[:1],f,"timeout",p.Next);err==nil{t.Fatal("changed roster accepted")}
 seen:=map[struct{v string;id int64}]bool{}
 total:=0
 for {
  for _,e:=range p.Events{
   k:=struct{v string;id int64}{e.VolumeID,e.ID}
   if seen[k]||e.Summary!="shared timeout"{t.Fatalf("unexpected event %+v",e)}
   seen[k]=true;total++
  }
  if p.Next==nil{break}
  p,err=SearchEventVolumes(ctx,paths,f,"timeout",p.Next);if err!=nil{t.Fatal(err)}
 }
 if total!=6{t.Fatalf("expected 6 rows, got %d",total)}
 if _,err:=SearchEventVolumes(ctx,[]string{paths[0],paths[0]},f,"",nil);err==nil{t.Fatal("duplicate identity accepted")}
}
