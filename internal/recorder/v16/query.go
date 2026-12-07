package v16

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
)

// VolumeCursor uses a total ordering independent of volume creation order.
type VolumeCursor struct {
	CreatedAt int64
	Volume string
	EventID int64
}

type VolumeFilter struct {
	SessionUID string
	Direction string
	Status string
	FromMS, ToMS *int64
	Before *VolumeCursor
	Limit int
}

type VolumeEvent struct {
	VolumeCursor
	SessionUID, RequestID, Direction, Status, Summary, MetaJSON string
	RTTUS sql.NullInt64
	PayloadLen int
}

// QueryVolumes searches a bounded set of new-format volumes, without loading
// raw payloads. A page is ordered by (timestamp, volume basename, event ID)
// descending. New writes can change the result between pages; this is not a
// cross-database snapshot. Errors never silently omit an unreadable volume.
func QueryVolumes(ctx context.Context, dir string, f VolumeFilter) ([]VolumeEvent,error) {
	if f.Limit==0 { f.Limit=100 }
	if f.Limit<0 || f.Limit>1000 { return nil,errors.New("invalid volume query limit") }
	if f.FromMS!=nil && f.ToMS!=nil && *f.FromMS>*f.ToMS {return nil,errors.New("invalid time range")}
	files,err:=VolumeFiles(dir);if err!=nil{return nil,err}
	if len(files)>256 {return nil,errors.New("too many volumes; select a smaller recording directory")}
	out:=make([]VolumeEvent,0,f.Limit)
	for _,p:=range files {
		if err:=ctx.Err();err!=nil{return nil,err}
		part,err:=queryVolume(ctx,p,f);if err!=nil{return nil,fmt.Errorf("query volume %s: %w",filepath.Base(p),err)}
		out=append(out,part...)
		sort.Slice(out,func(i,j int)bool{return newerVolumeEvent(out[i].VolumeCursor,out[j].VolumeCursor)})
		if len(out)>f.Limit {out=out[:f.Limit]}
	}
	return out,nil
}

func newerVolumeEvent(a,b VolumeCursor)bool{
	if a.CreatedAt!=b.CreatedAt{return a.CreatedAt>b.CreatedAt}
	if a.Volume!=b.Volume{return a.Volume>b.Volume}
	return a.EventID>b.EventID
}

func queryVolume(ctx context.Context,path string,f VolumeFilter)([]VolumeEvent,error){
	db,err:=sql.Open(driverName,readDSN(path));if err!=nil{return nil,err};defer db.Close()
	db.SetMaxOpenConns(1)
	name:=filepath.Base(path)
	query:=`SELECT e.id,e.created_at,s.session_uid,e.request_id,e.direction,e.status,e.summary,e.meta_json,e.rtt_us,e.payload_len FROM events e JOIN sessions s ON s.id=e.session_id WHERE 1=1`
	var args []any
	if f.SessionUID!=""{query+=" AND s.session_uid=?";args=append(args,f.SessionUID)}
	if f.Direction!=""{query+=" AND e.direction=?";args=append(args,f.Direction)}
	if f.Status!=""{query+=" AND e.status=?";args=append(args,f.Status)}
	if f.FromMS!=nil{query+=" AND e.created_at>=?";args=append(args,*f.FromMS)}
	if f.ToMS!=nil{query+=" AND e.created_at<=?";args=append(args,*f.ToMS)}
	if c:=f.Before;c!=nil{
		switch {
		case name<c.Volume:query+=" AND e.created_at<=?";args=append(args,c.CreatedAt)
		case name>c.Volume:query+=" AND e.created_at<?";args=append(args,c.CreatedAt)
		default:query+=" AND (e.created_at<? OR (e.created_at=? AND e.id<?))";args=append(args,c.CreatedAt,c.CreatedAt,c.EventID)
		}
	}
	query+=" ORDER BY e.created_at DESC,e.id DESC LIMIT ?";args=append(args,f.Limit)
	rows,err:=db.QueryContext(ctx,query,args...);if err!=nil{return nil,err};defer rows.Close()
	var out []VolumeEvent
	for rows.Next(){
		e:=VolumeEvent{VolumeCursor:VolumeCursor{Volume:name}}
		if err:=rows.Scan(&e.EventID,&e.CreatedAt,&e.SessionUID,&e.RequestID,&e.Direction,&e.Status,&e.Summary,&e.MetaJSON,&e.RTTUS,&e.PayloadLen);err!=nil{return nil,err}
		out=append(out,e)
	}
	return out,rows.Err()
}
