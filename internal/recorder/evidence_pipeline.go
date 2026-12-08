package recorder

import (
 "context"
 "errors"
 "time"
)

// The two stages overlap only adjacent groups. Each group has durable external
// evidence before its own compatibility commit. The compatibility writer is
// unique and FIFO. No extra unbounded channel or retry of uncertain commits.
type pendingCompatibility struct{
 items []item
 done chan error
}
func(r *Recorder)commitCompatibility(items []item)error{
 var err error
 for attempt:=0;attempt<3;attempt++{
  err=r.insert(items)
  if err==nil||errors.Is(err,ErrCommitOutcomeUnknown)||!isBusy(err){return err}
  if attempt<2{time.Sleep(time.Duration(25<<attempt)*time.Millisecond)}
 }
 return err
}
func(r *Recorder)accountPipelineFailure(items []item,err error,unknown bool){
 if len(items)==0{return}
 if err!=nil{
  failure:=batchFailure(items,err)
  r.writeErr.CompareAndSwap(nil,&failure)
 }
 n:=int64(len(items))
 if unknown{r.OutcomeUnknown.Add(n)}else{r.Uncommitted.Add(n)}
 r.Dropped.Add(n)
 for _,it:=range items{if it.capture!=nil{
  if unknown{r.captureGaps.noteSession(it.session,"COMMIT_UNKNOWN")}else{r.captureGaps.noteSession(it.session,"UNCOMMITTED")}
 }}
}
// One ready group plus one collector-owned group may be staged ahead of
// the evidence writer. Each keeps the existing count and 16 MiB bounds.
// The ingress channel and capture-slot limits are unchanged. The collector
// never performs disk I/O, and the writer is still the sole ordered evidence
// writer. A nil group is an idle maintenance request, not a record batch.
func (r *Recorder) collectEvidenceGroups(ready chan<- []item) {
 defer close(ready)
 tick:=time.NewTicker(150*time.Millisecond)
 defer tick.Stop()
 var batch []item
 bytes:=0
 limit:=evrGroupLimit
 flush:=func(){
  if len(batch)==0{return}
  ready<-batch
  batch=nil;bytes=0;limit=evrGroupLimit
 }
 consume:=func(it item){
  if it.capture!=nil{<-r.captureSlots}
  n:=queuedItemBytes(it)
  if len(batch)>0&&(bytes+n>maxBatchBytes||(it.capture!=nil&&len(batch)>=networkGroupLimit)){flush()}
  if it.capture!=nil{limit=networkGroupLimit}
  batch=append(batch,it);bytes+=n
  if len(batch)>=limit||bytes>=maxBatchBytes{flush()}
 }
 for{
  select{
  case it,ok:=<-r.ch:
   if !ok{flush();return}
   consume(it)
  case <-tick.C:
   queued:=len(r.ch)
   if len(batch)>0&&!canFillEvidenceGroup(len(batch),queued,limit){
    for i:=0;i<queued;i++{
     consume(<-r.ch) // sole receiver; snapshot count cannot shrink elsewhere
     if len(batch)==0{break}
    }
    flush()
   }
   if len(batch)==0&&len(r.ch)==0{
    // Do not occupy the collector while a previous group is waiting.
    // A later tick or final close will retry idle maintenance.
    select{case ready<-nil:default:}
   }
  }
 }
}

func(r *Recorder)loopEvidencePipeline(){
 ready:=make(chan []item,1)
 go r.collectEvidenceGroups(ready)
 var pending *pendingCompatibility
 failed:=false
 await:=func(){
  if pending==nil{return}
  start:=time.Now()
  err:=<-pending.done
  r.pipelineWaitNS.Add(time.Since(start).Nanoseconds())
  if err!=nil{
   r.accountPipelineFailure(pending.items,err,errors.Is(err,ErrCommitOutcomeUnknown));failed=true
  }else{
   r.Committed.Add(int64(len(pending.items)))
   if r.autoFault{r.queuePacketFaults(pending.items)}
  }
  clear(pending.items);pending=nil
 }
 discard:=func(batch []item){
  r.accountPipelineFailure(batch,nil,false)
  clear(batch)
 }
 flush:=func(batch []item){
  if failed{discard(batch);return}
  if r.writeErr.Load()!=nil{await();if failed{discard(batch);return}}
  err:=r.evidence.write(context.Background(),batch)
  if err==nil{err=r.evidence.writeNetwork(context.Background(),batch)}
  // Resolve the earlier compatibility transaction even on evidence failure.
  await()
  if err!=nil{
   r.accountPipelineFailure(batch,err,false);failed=true
   clear(batch);return
  }
  if failed{discard(batch);return}
  p:=&pendingCompatibility{items:batch,done:make(chan error,1)}
  pending=p
  r.pipelineGroups.Add(1)
  go func(){
   err:=r.commitCompatibility(p.items)
   if err!=nil{
    failure:=batchFailure(p.items,err)
    r.writeErr.CompareAndSwap(nil,&failure)
   }
   p.done<-err
  }()
 }
 lastMaintenance:=time.Now()
 for batch:=range ready{
  if len(batch)==0{
   // Idle markers are FIFO with earlier groups, so fault windows cannot
   // observe only their still-in-flight compatibility transaction.
   await()
   if r.autoFault&&!failed{r.finishAutoFaults()}
   r.flushCaptureGaps()
   lastMaintenance=time.Now()
   continue
  }
  flush(batch)
  if time.Since(lastMaintenance)>=150*time.Millisecond{
   r.flushCaptureGaps()
   lastMaintenance=time.Now()
  }
 }
 // Do not exit early on failure: all accepted ingress/staged records must
 // be committed, explicitly uncommitted, or accounted as outcome unknown.
 await()
 r.flushCaptureGaps()
 if r.CaptureGapError()==nil{r.flushCaptureGaps()}
 if r.autoFault&&!failed{r.finishAutoFaults()}
}

func canFillEvidenceGroup(batch,queued,limit int)bool{return batch>0&&batch<limit&&queued>=limit-batch}
