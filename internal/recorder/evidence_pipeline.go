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
func(r *Recorder)loopEvidencePipeline(){
 tick:=time.NewTicker(150*time.Millisecond);defer tick.Stop()
 var batch []item
 bytes:=0
 limit:=evrGroupLimit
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
 discard:=func(){
  r.accountPipelineFailure(batch,nil,false)
  clear(batch);batch=nil;bytes=0;limit=evrGroupLimit
 }
 flush:=func(){
  if len(batch)==0{return}
  if failed{discard();return}
  // If the previous writer has already failed, avoid creating more segments.
  if r.writeErr.Load()!=nil{await();if failed{discard();return}}
  err:=r.evidence.write(context.Background(),batch)
  if err==nil{err=r.evidence.writeNetwork(context.Background(),batch)}
  // Even when evidence fails, resolve the earlier compatibility transaction
  // before declaring the pipeline stopped.
  await()
  if err!=nil{
   r.accountPipelineFailure(batch,err,false);failed=true
   clear(batch);batch=nil;bytes=0;limit=evrGroupLimit;return
  }
  if failed{discard();return}
  p:=&pendingCompatibility{items:batch,done:make(chan error,1)}
  pending=p
  batch=nil;bytes=0;limit=evrGroupLimit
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
 consume:=func(it item){
  if it.capture!=nil{<-r.captureSlots}
  if failed{
   r.accountPipelineFailure([]item{it},nil,false)
   return
  }
  // External segment writers split each type into at most 500 records.
  // Decoded EVR packets can amortize FULL commits across more segments
  // during backlog. A group containing capture data uses a separate, smaller bound.
  n:=queuedItemBytes(it)
  if len(batch)>0&&(bytes+n>maxBatchBytes||(it.capture!=nil&&len(batch)>=networkGroupLimit)){flush()}
  if failed{r.accountPipelineFailure([]item{it},nil,false);return}
  if it.capture!=nil{limit=networkGroupLimit}
  batch=append(batch,it);bytes+=n
  if len(batch)>=limit||bytes>=maxBatchBytes{flush()}
 }
 for{
  select{
  case it,ok:=<-r.ch:
   if !ok{
    flush();await()
    r.flushCaptureGaps()
    if r.CaptureGapError()==nil{r.flushCaptureGaps()}
    if r.autoFault&&!failed{r.finishAutoFaults()}
    return
   }
   consume(it)
  case <-tick.C:
   // Coalesce the already queued partial group before a timed commit.
   // Snapshot the ready count: never wait for future arrivals, and keep
   // the existing record/byte bounds and FIFO accounting.
   queued:=len(r.ch)
   if !failed&&len(batch)>0&&!canFillEvidenceGroup(len(batch),queued,limit){
    for i:=0;i<queued;i++{
     consume(<-r.ch) // this loop is the only receiver
     if failed||len(batch)==0{break}
    }
    flush()
   }else if failed||len(batch)==0{flush()}
   // When the input queue drains, resolve the last group before finalizing
   // windows, so a fault never sees only an in-flight compatibility commit.
   if len(r.ch)==0{await();if r.autoFault&&!failed{r.finishAutoFaults()}}
   r.flushCaptureGaps()
  }
 }
}

func canFillEvidenceGroup(batch,queued,limit int)bool{return batch>0&&batch<limit&&queued>=limit-batch}
