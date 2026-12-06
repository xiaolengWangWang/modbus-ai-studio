package recorder

import (
 "context"
 "crypto/sha256"
 "encoding/hex"
 "encoding/json"
 "errors"
 "fmt"
 "os"
 "path/filepath"
 "sort"
 "strings"
 "time"
)

const MaxSearchVolumes=32
type VolumeSearchBound struct {
 VolumeID string `json:"volumeID"`
 Highwater int64 `json:"highwater,string"`
}
type MultiVolumeCursor struct {
 Bounds []VolumeSearchBound `json:"bounds"`
 FilterKey string `json:"filterKey"`
 BeforeMS int64 `json:"beforeMS,string"`
 BeforeVolume string `json:"beforeVolume"`
 BeforeID int64 `json:"beforeID,string"`
}
type VolumeSearchEvent struct {
 VolumeID, Name string
 UnifiedEvent
}
type VolumeSearchPage struct {
 Events []VolumeSearchEvent
 Next *MultiVolumeCursor
}

// SearchEventVolumes uses a bounded roster of read-only volumes and time-based
// keyset pagination. New inserts/backfills are excluded by the first page's
// highwater marks. Deletion is still visible; this is not a frozen DB snapshot.
// Duplicate volume identities (e.g. source + its backup) are rejected.
type eventSearchSource struct {
 name, key string
 read func(context.Context,func(*UnifiedVolume)error)error
}
func fileSearchSource(path string) eventSearchSource {
 return eventSearchSource{name:filepath.Base(path),key:"file:"+path,read:func(ctx context.Context,fn func(*UnifiedVolume)error)error{
  if err:=ctx.Err();err!=nil{return err}
  info,err:=os.Lstat(path);if err!=nil{return err}
  if !info.Mode().IsRegular(){return errors.New("search volume must be a regular file")}
  v,err:=OpenEventVolume(path);if err!=nil{return err}
  defer v.Close()
  return fn(v)
 }}
}
func SearchEventVolumes(ctx context.Context,paths []string,f UnifiedFilter,term string,cursor *MultiVolumeCursor)(VolumeSearchPage,error){
 if len(paths)<1||len(paths)>MaxSearchVolumes{return VolumeSearchPage{},fmt.Errorf("select 1..%d volumes",MaxSearchVolumes)}
 sources:=make([]eventSearchSource,0,len(paths))
 for _,path:=range paths{sources=append(sources,fileSearchSource(path))}
 return searchSources(ctx,sources,f,term,cursor)
}
func searchSources(ctx context.Context,sources []eventSearchSource,f UnifiedFilter,term string,cursor *MultiVolumeCursor)(VolumeSearchPage,error){
 var page VolumeSearchPage
 if len(sources)<1||len(sources)>MaxSearchVolumes{return page,fmt.Errorf("select 1..%d volumes",MaxSearchVolumes)}
 if f.Cursor!=(UnifiedCursor{}){return page,errors.New("single-volume cursor not allowed")}
 if f.Direction!=""&&f.Direction!="TX"&&f.Direction!="RX"&&f.Direction!="SYS"{return page,errors.New("invalid direction")}
 term=strings.TrimSpace(term)
 if len(term)>1024{return page,errors.New("FTS term too long")}
 if f.Limit<=0{f.Limit=100};f.Limit=min(f.Limit,100)
 keys:=make([]string,0,len(sources))
 for _,source:=range sources{keys=append(keys,source.key)}
 sort.Strings(keys)
 filterJSON,err:=json.Marshal(struct{Filter UnifiedFilter;Term string;Sources []string}{f,term,keys});if err!=nil{return page,err}
 digest:=sha256.Sum256(filterJSON);key:=hex.EncodeToString(digest[:])
 ctx,cancel:=context.WithTimeout(ctx,15*time.Second);defer cancel()
 bounds:=map[string]int64{}
 if cursor!=nil{
  if cursor.FilterKey!=key||len(cursor.Bounds)!=len(sources)||cursor.BeforeID<=0||cursor.BeforeVolume==""{return page,errors.New("invalid search cursor; restart search")}
  for _,b:=range cursor.Bounds{
   if b.VolumeID==""||b.Highwater<0{return page,errors.New("invalid volume bound")}
   if _,ok:=bounds[b.VolumeID];ok{return page,errors.New("duplicate cursor volume")}
   bounds[b.VolumeID]=b.Highwater
  }
  if n,ok:=bounds[cursor.BeforeVolume];!ok||cursor.BeforeID>n{return page,errors.New("invalid cursor position")}
 }
 seen:=map[string]bool{}
 var roster []VolumeSearchBound
 var all []VolumeSearchEvent
 for _,source:=range sources{
  if err:=ctx.Err();err!=nil{return page,err}
  err:=source.read(ctx,func(v *UnifiedVolume)error{
   items,bound,err:=searchOneVolume(ctx,v,source.name,f,term,cursor,bounds,seen)
   if err!=nil{return err}
   seen[bound.VolumeID]=true
   roster=append(roster,bound);all=append(all,items...)
   return nil
  })
  if err!=nil{return page,fmt.Errorf("%s: %w",source.name,err)}
 }
 sort.Slice(all,func(i,j int)bool{
  a,b:=all[i],all[j]
  if a.CreatedAt!=b.CreatedAt{return a.CreatedAt>b.CreatedAt}
  if a.VolumeID!=b.VolumeID{return a.VolumeID>b.VolumeID}
  return a.ID>b.ID
 })
 page.Events=all
 if len(all)>f.Limit{
  page.Events=all[:f.Limit]
  last:=page.Events[len(page.Events)-1]
  page.Next=&MultiVolumeCursor{Bounds:roster,FilterKey:key,BeforeMS:last.CreatedAt,BeforeVolume:last.VolumeID,BeforeID:last.ID}
 }
 return page,nil
}

func searchOneVolume(ctx context.Context,v *UnifiedVolume,name string,f UnifiedFilter,term string,cursor *MultiVolumeCursor,bounds map[string]int64,seen map[string]bool)([]VolumeSearchEvent,VolumeSearchBound,error){
 b:=VolumeSearchBound{VolumeID:v.ID}
 if seen[v.ID]{return nil,b,errors.New("duplicate volume identity; select only one copy")}
 table,fts:="events","events_fts"
 if v.live{table,fts="live_events","live_events_fts"}
 if cursor==nil{
  if err:=v.db.QueryRowContext(ctx,"SELECT coalesce(max(id),0) FROM "+table).Scan(&b.Highwater);err!=nil{return nil,b,err}
 }else{
  n,ok:=bounds[v.ID];if !ok{return nil,b,errors.New("volume roster changed; restart search")};b.Highwater=n
 }
 q:="SELECT e.id,s.session_uid,e.request_id,e.direction,e.status,e.created_at,e.rtt_us,e.payload_len,e.summary FROM "+table+" e JOIN sessions s ON s.id=e.session_id WHERE e.id<=?"
 args:=[]any{b.Highwater}
 if cursor!=nil{
  switch {
  case v.ID<cursor.BeforeVolume:q+=" AND e.created_at<=?";args=append(args,cursor.BeforeMS)
  case v.ID>cursor.BeforeVolume:q+=" AND e.created_at<?";args=append(args,cursor.BeforeMS)
  default:q+=" AND (e.created_at<? OR (e.created_at=? AND e.id<?))";args=append(args,cursor.BeforeMS,cursor.BeforeMS,cursor.BeforeID)
  }
 }
 if f.SessionUID!=""{q+=" AND s.session_uid=?";args=append(args,f.SessionUID)}
 if f.Direction!=""{q+=" AND e.direction=?";args=append(args,f.Direction)}
 if f.ErrorsOnly{q+=" AND e.status!='SUCCESS'"}
 if f.FromMS!=nil{q+=" AND e.created_at>=?";args=append(args,*f.FromMS)}
 if f.ToMS!=nil{q+=" AND e.created_at<=?";args=append(args,*f.ToMS)}
 if term!=""{q+=" AND e.id IN (SELECT rowid FROM "+fts+" WHERE "+fts+" MATCH ?)";args=append(args,term)}
 q+=" ORDER BY e.created_at DESC,e.id DESC LIMIT ?";args=append(args,f.Limit+1)
 rows,err:=v.db.QueryContext(ctx,q,args...);if err!=nil{return nil,b,err};defer rows.Close()
 var out []VolumeSearchEvent
 for rows.Next(){
  e:=VolumeSearchEvent{VolumeID:v.ID,Name:name}
  if err:=rows.Scan(&e.ID,&e.SessionUID,&e.RequestID,&e.Direction,&e.Status,&e.CreatedAt,&e.RTTUS,&e.PayloadLen,&e.Summary);err!=nil{return nil,b,err}
  out=append(out,e)
 }
 return out,b,rows.Err()
}
