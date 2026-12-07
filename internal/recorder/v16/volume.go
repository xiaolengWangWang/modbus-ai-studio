package v16

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const MaxVolumeBytes int64 = 50 << 20

// VolumeWriter creates a new, independently reserved database at startup and
// rotates before writing on date change or when the current logical page
// count plus conservative batch headroom approaches its configured cap.
// The cap covers the SQLite database pages, not WAL or filesystem overhead.
type VolumeWriter struct {
	mu sync.Mutex
	dir string
	profile Profile
	active *Store
	day string
	closed bool
	limit int64
	clock func() time.Time
}

func OpenVolumeWriter(ctx context.Context,dir string,profile Profile)(*VolumeWriter,error){
	return openVolumeWriter(ctx,dir,profile,MaxVolumeBytes,time.Now)
}
func openVolumeWriter(ctx context.Context,dir string,profile Profile,limit int64,clock func()time.Time)(*VolumeWriter,error){
	if strings.TrimSpace(dir)=="" {return nil,errors.New("missing recorder directory")}
	if err:=os.MkdirAll(dir,0700);err!=nil{return nil,err}
	w:=&VolumeWriter{dir:dir,profile:profile,limit:limit,clock:clock}
	if err:=w.rotate(ctx);err!=nil{return nil,err}
	return w,nil
}

func (w *VolumeWriter) rotate(ctx context.Context)error{
	day:=w.clock().Format("20060102")
	f,err:=os.CreateTemp(w.dir,"modbus-v1600-"+day+"-*.sqlite3");if err!=nil{return err}
	path:=f.Name()
	if err=f.Close();err!=nil{os.Remove(path);return err}
	s,err:=OpenUnifiedDB(ctx,path,w.profile)
	if err!=nil{os.Remove(path);return err}
	fail:=func(cause error)error{_ = s.Close();return cause}
	var pageSize,pages,actual int64
	if err=s.writer.QueryRowContext(ctx,"PRAGMA page_size").Scan(&pageSize);err!=nil{return fail(err)}
	if err=s.writer.QueryRowContext(ctx,"PRAGMA page_count").Scan(&pages);err!=nil{return fail(err)}
	if pageSize<=0 || pages>w.limit/pageSize{return fail(errors.New("schema exceeds volume page cap"))}
	if err=s.writer.QueryRowContext(ctx,fmt.Sprintf("PRAGMA max_page_count=%d",w.limit/pageSize)).Scan(&actual);err!=nil{return fail(err)}
	if actual>w.limit/pageSize{return fail(errors.New("volume page cap not applied"))}
	if w.active!=nil{
		if err=w.active.Close();err!=nil {w.active=nil;return fail(err)}
	}
	w.active=s;w.day=day
	return nil
}

func (w *VolumeWriter) AppendBatch(ctx context.Context,session Session,events []Event)error{
	if len(events)==0{return nil}
	if len(events)>100{return errors.New("batch exceeds 100 events")}
	w.mu.Lock();defer w.mu.Unlock()
	if w.closed||w.active==nil{return ErrQueueClosed}
	// Include metadata, payload, FTS and index overhead. The hard SQLite
	// page cap remains authoritative even when estimation is insufficient.
	var estimate int64=256<<10
	for _,e:=range events{
		estimate+=2*int64(len(e.Raw)+len(e.MetaJSON)+len(e.Summary)+len(e.RequestID)+len(e.Status)+len(e.Direction))+4096
	}
	estimate+=2*int64(len(session.ConfigJSON)+len(session.Target)+len(session.UID))
	if estimate>w.limit{return errors.New("batch too large for volume")}
	var pages,pageSize int64
	if err:=w.active.writer.QueryRowContext(ctx,"PRAGMA page_count").Scan(&pages);err!=nil{return err}
	if err:=w.active.writer.QueryRowContext(ctx,"PRAGMA page_size").Scan(&pageSize);err!=nil{return err}
	if w.clock().Format("20060102")!=w.day||pages*pageSize+estimate>w.limit{
		if err:=w.rotate(ctx);err!=nil{return err}
	}
	// Do not retry a transaction that failed after a possible commit.
	return w.active.AppendBatch(ctx,session,events)
}

func (w *VolumeWriter) NewAsyncWriter()*AsyncWriter{return newAsyncWriter(w.AppendBatch)}
func (w *VolumeWriter) Path()string{
	w.mu.Lock();defer w.mu.Unlock()
	if w.active==nil{return ""}
	return w.active.Path()
}
func (w *VolumeWriter) Close()error{
	w.mu.Lock();defer w.mu.Unlock()
	if w.closed{return nil}
	w.closed=true
	if w.active!=nil{return w.active.Close()}
	return nil
}

// VolumeFiles returns only new-format regular database files. Sort order is
// lexical, not an event-time guarantee within one day.
func VolumeFiles(dir string)([]string,error){
	entries,err:=os.ReadDir(dir);if err!=nil{return nil,err}
	out:=make([]string,0)
	for _,e:=range entries{
		if !strings.HasPrefix(e.Name(),"modbus-v1600-")||!strings.HasSuffix(e.Name(),".sqlite3"){continue}
		info,err:=e.Info();if err!=nil{return nil,err}
		if info.Mode().IsRegular(){out=append(out,filepath.Join(dir,e.Name()))}
	}
	sort.Strings(out)
	return out,nil
}
