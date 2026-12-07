package v16

import (
	"context"
	"errors"
	"sync"
	"time"
)

const (
	queueLimit = 4096
	queueByteLimit = 32 << 20
	batchByteLimit = 16 << 20
)

var ErrQueueFull = errors.New("SQLite recorder queue full")
var ErrQueueClosed = errors.New("SQLite recorder queue closed")

type queuedEvent struct {
	session Session
	event Event
	size int
}

// AsyncWriter serializes a bounded queue into single-session transactions.
// The caller owns Store and must close the writer before closing Store.
// Failed and commit-uncertain events remain inspectable; no automatic replay.
type AsyncWriter struct {
	appendBatch func(context.Context,Session,[]Event)error
	mu sync.Mutex
	ch chan queuedEvent
	done chan struct{}
	closed bool
	pending, bytes int
	err error
	failed []queuedEvent
	dropped uint64
}

type QueueStats struct {
	Pending, Bytes, Retained int
	Dropped uint64
	Err error
}

func NewAsyncWriter(store *Store) (*AsyncWriter,error) {
	if store==nil || store.writer==nil { return nil,errors.New("SQLite store unavailable") }
	return newAsyncWriter(store.AppendBatch),nil
}

func newAsyncWriter(appendBatch func(context.Context,Session,[]Event)error)*AsyncWriter {
	w:= &AsyncWriter{appendBatch:appendBatch,ch:make(chan queuedEvent,queueLimit),done:make(chan struct{})}
	go w.loop()
	return w
}

func (w *AsyncWriter) Enqueue(session Session,e Event) error {
	size:=len(e.Raw)+len(e.MetaJSON)+len(e.Summary)+len(e.Status)+len(e.Direction)+len(e.RequestID)+len(session.UID)+len(session.Target)+len(session.ConfigJSON)+256
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed { return ErrQueueClosed }
	if w.err!=nil { w.dropped++;return w.err }
	if size>batchByteLimit || w.pending>=queueLimit || size>queueByteLimit-w.bytes {
		w.dropped++
		return ErrQueueFull
	}
	e.Raw=append([]byte(nil),e.Raw...)
	if e.RTTUS!=nil { v:=*e.RTTUS;e.RTTUS=&v }
	w.pending++
	w.bytes+=size
	w.ch<-queuedEvent{session,e,size}
	return nil
}

func (w *AsyncWriter) Stats() QueueStats {
	w.mu.Lock()
	defer w.mu.Unlock()
	return QueueStats{w.pending,w.bytes,len(w.failed),w.dropped,w.err}
}

func (w *AsyncWriter) loop() {
	defer close(w.done)
	ticker:=time.NewTicker(150*time.Millisecond)
	defer ticker.Stop()
	batch:=make([]queuedEvent,0,100)
	size:=0
	flush:=func(){
		if len(batch)==0 {return}
		w.mu.Lock()
		err:=w.err
		w.mu.Unlock()
		if err==nil {
			events:=make([]Event,len(batch))
			for i,it:=range batch {events[i]=it.event}
			ctx,cancel:=context.WithTimeout(context.Background(),10*time.Second)
			err=w.appendBatch(ctx,batch[0].session,events)
			cancel()
		}
		w.mu.Lock()
		if err!=nil {
			if w.err==nil {w.err=err}
			w.failed=append(w.failed,batch...)
		} else {
			w.pending-=len(batch)
			w.bytes-=size
		}
		w.mu.Unlock()
		clear(batch);batch=batch[:0];size=0
	}
	for {
		select {
		case it,ok:=<-w.ch:
			if !ok {flush();return}
			if len(batch)>0 && (it.session!=batch[0].session || it.size>batchByteLimit-size) {flush()}
			batch=append(batch,it);size+=it.size
			if len(batch)==100 {flush()}
		case <-ticker.C:flush()
		}
	}
}

// RetainedRecord preserves the session identity required to reconcile a failed
// event across independently numbered SQLite volumes.
type RetainedRecord struct {
	Session Session
	Event Event
}

// RetainedRecords returns detached failure evidence with session metadata.
func (w *AsyncWriter) RetainedRecords() []RetainedRecord {
	w.mu.Lock()
	defer w.mu.Unlock()
	out:=make([]RetainedRecord,0,len(w.failed))
	for _,it:=range w.failed {
		e:=it.event
		e.Raw=append([]byte(nil),e.Raw...)
		if e.RTTUS!=nil {v:=*e.RTTUS;e.RTTUS=&v}
		out=append(out,RetainedRecord{Session:it.session,Event:e})
	}
	return out
}

// RetainedEvents returns a detached copy of events whose persistence failed or
// is uncertain. The caller must reconcile with SQLite before any recovery.
func (w *AsyncWriter) RetainedEvents() []Event {
	w.mu.Lock()
	defer w.mu.Unlock()
	out:=make([]Event,0,len(w.failed))
	for _,it:=range w.failed {
		e:=it.event;e.Raw=append([]byte(nil),e.Raw...)
		if e.RTTUS!=nil {v:=*e.RTTUS;e.RTTUS=&v}
		out=append(out,e)
	}
	return out
}

func (w *AsyncWriter) Close() error {
	w.mu.Lock()
	if !w.closed {w.closed=true;close(w.ch)}
	w.mu.Unlock()
	<-w.done
	return w.Stats().Err
}
