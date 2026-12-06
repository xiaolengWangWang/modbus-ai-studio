package recorder

import (
 "context"
 "errors"
 "math"
 "os"
 "path/filepath"
 "strconv"
 "sync/atomic"
 "time"
)

var ErrCaptureSpace=errors.New("low-priority NETWORK capture rejected by space protection")
const captureMinimumFree int64=128<<20
const captureLogicalReserve int64=32<<20
const captureResumeFree int64=192<<20
const captureResumeLogical int64=48<<20

type CaptureSpaceStatus struct{
 Enabled bool `json:"enabled"`
 UsedBytes int64 `json:"used_bytes"`
 LimitBytes int64 `json:"limit_bytes"`
 FreeBytes int64 `json:"free_bytes"`
 SampledAtMS int64 `json:"sampled_at_ms"`
 Reason string `json:"reason,omitempty"`
}
type captureSpaceMonitor struct{
 state atomic.Pointer[CaptureSpaceStatus]
 limit int64
 cancel context.CancelFunc
 done chan struct{}
}
func(r *Recorder)startCaptureSpaceMonitor()error{
 if os.Getenv("MODBUS_LOW_PRIORITY_NETWORK")!="1"{return nil}
 // ERROR_AUTO may need these NETWORK bytes in a later fault window.
 // Do not silently classify them as discardable in that mode.
 if r.autoFault{return errors.New("low-priority NETWORK suppression incompatible with ERROR_AUTO")}
 limit:=int64(math.MaxInt64)
 if value:=os.Getenv("MODBUS_EVIDENCE_BUDGET_BYTES");value!=""{
  var err error
  limit,err=strconv.ParseInt(value,10,64)
  if err!=nil||limit<=0{return errors.New("invalid capture space budget")}
 }
 ctx,cancel:=context.WithCancel(context.Background())
 m:=&captureSpaceMonitor{limit:limit,cancel:cancel,done:make(chan struct{})}
 r.captureSpace=m
 r.sampleCaptureSpace(ctx,m)
 go func(){
  defer close(m.done)
  tick:=time.NewTicker(2*time.Second);defer tick.Stop()
  for{
   select{case <-ctx.Done():return;case <-tick.C:r.sampleCaptureSpace(ctx,m)}
  }
 }()
 return nil
}
func(r *Recorder)sampleCaptureSpace(ctx context.Context,m *captureSpaceMonitor){
 state:=CaptureSpaceStatus{Enabled:true,LimitBytes:m.limit,SampledAtMS:time.Now().UnixMilli(),FreeBytes:-1}
 logicalReserve,minimumFree:=captureLogicalReserve,captureMinimumFree
 if prior:=m.state.Load();prior!=nil&&prior.Reason!=""{logicalReserve=captureResumeLogical;minimumFree=captureResumeFree}
 if m.limit!=math.MaxInt64{
  plan,err:=PlanEvidenceSpace(ctx,r.root,m.limit)
  if err!=nil{state.Reason="SPACE_UNKNOWN";m.state.Store(&state);return}
  state.UsedBytes=plan.UsedBytes
  if plan.UsedBytes>=m.limit||m.limit-plan.UsedBytes<logicalReserve{state.Reason="SPACE_BUDGET";m.state.Store(&state);return}
 }
 free,err:=captureDiskFree(filepath.Dir(r.root))
 if err!=nil{state.Reason="SPACE_UNKNOWN"}else{
  state.FreeBytes=free
  if free<minimumFree{state.Reason="SPACE_LOW"}
 }
 m.state.Store(&state)
}
func(r *Recorder)CaptureSpaceStatus()CaptureSpaceStatus{
 if r.captureSpace==nil{return CaptureSpaceStatus{}}
 if state:=r.captureSpace.state.Load();state!=nil{
  s:=*state
  if age:=time.Now().UnixMilli()-s.SampledAtMS;age<0||age>10000{s.Reason="SPACE_UNKNOWN"}
  return s
 }
 return CaptureSpaceStatus{Enabled:true,Reason:"SPACE_UNKNOWN",FreeBytes:-1}
}
func(r *Recorder)checkLowPriorityCapture(session int64)error{
 reason:=r.CaptureSpaceStatus().Reason
 if reason==""{return nil}
 r.mu.RLock();defer r.mu.RUnlock()
 if r.closed.Load(){r.RejectedClosed.Add(1);r.Dropped.Add(1);return ErrClosed}
 if r.writeErr.Load()!=nil{r.captureGaps.noteSession(session,"WRITE_FAILED");r.RejectedWriteFailed.Add(1);r.Dropped.Add(1);return ErrWriteFailed}
 r.captureGaps.noteSession(session,reason)
 r.RejectedSpace.Add(1);r.Dropped.Add(1)
 return ErrCaptureSpace
}
