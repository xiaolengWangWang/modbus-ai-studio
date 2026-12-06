package recorder

import (
 "context"
 "database/sql"
 "errors"
 "fmt"
 "os"
 "path/filepath"
 "time"
)

// A passive checkpoint may move data pages while a writer is active. It
// never requests RESTART/TRUNCATE during recording. FULL remains in effect
// for every index commit and for the checkpoint connection. A larger
// connection-local auto-checkpoint threshold is a fallback, not a WAL cap.
const evidenceCheckpointTrigger int64=8<<20
func(s *evrStore)startCheckpointWorker(queuePressure func()bool){
 ctx,cancel:=context.WithCancel(context.Background())
 s.checkpointCancel=cancel;s.checkpointDone=make(chan struct{})
 go func(){
  defer close(s.checkpointDone)
  db,err:=sql.Open(driverName,fileURI(filepath.Join(s.dir,"index.sqlite"))+"?mode=rw&_pragma=busy_timeout(0)&_pragma=synchronous(FULL)")
  if err!=nil{s.checkpointErr.Store(&err);return}
  defer db.Close()
  db.SetMaxOpenConns(1)
  tick:=time.NewTicker(2*time.Second);defer tick.Stop()
  var lastAttempt time.Time
  var lastCommits int64
  incomplete:=false
  for{
   select{
   case <-ctx.Done():return
   case <-tick.C:
    info,err:=os.Stat(filepath.Join(s.dir,"index.sqlite-wal"))
    if errors.Is(err,os.ErrNotExist){continue}
    if err!=nil{s.checkpointErr.Store(&err);continue}
    atomicMax(&s.maxObservedWALBytes,info.Size())
    if info.Size()<evidenceCheckpointTrigger{continue}
    commits:=s.commitCount.Load()
    if queuePressure!=nil&&queuePressure(){s.checkpointDeferred.Add(1);continue}
    if !checkpointDue(time.Since(lastAttempt),commits-lastCommits,incomplete){s.checkpointDeferred.Add(1);continue}
    lastAttempt=time.Now();lastCommits=commits
    before:=s.checkpointBusy.Load()
    if err:=s.passiveCheckpoint(ctx,db);err!=nil{
     if ctx.Err()!=nil{return}
     s.checkpointErr.Store(&err)
    }
    incomplete=s.checkpointBusy.Load()>before
   }
  }
 }()
}
func(s *evrStore)passiveCheckpoint(ctx context.Context,db *sql.DB)error{
 s.checkpointActive.Store(true)
 s.checkpointStarted.Add(1)
 defer s.checkpointActive.Store(false)
 start:=time.Now()
 var busy,log,done int64
 err:=db.QueryRowContext(ctx,"PRAGMA wal_checkpoint(PASSIVE)").Scan(&busy,&log,&done)
 elapsed:=time.Since(start).Nanoseconds()
 s.checkpointCount.Add(1);s.checkpointNS.Add(elapsed);atomicMax(&s.maxCheckpointNS,elapsed)
 if err!=nil{
  if isBusy(err){s.checkpointBusy.Add(1);return nil}
  return err
 }
 if busy!=0||log<0||done<0||done<log{s.checkpointBusy.Add(1)}
 if done>=0{s.checkpointFrames.Add(done)}
 if log>=done&&done>=0{s.checkpointBacklog.Store(log-done)}
 // Negative page counts can indicate that no checkpoint ran (including
 // contention or an unopened WAL on a fresh connection). They are not
 // by themselves proof that the database left WAL mode.
 if busy!=0{return nil}
 if log<0||done<0{
  var mode string
  if err:=db.QueryRowContext(ctx,"PRAGMA journal_mode").Scan(&mode);err!=nil{
   if isBusy(err){return nil};return err
  }
  if mode!="wal"{return fmt.Errorf("evidence checkpoint not in WAL mode: %s",mode)}
 }
 return nil
}
func(s *evrStore)stopCheckpointWorker()error{
 if s.checkpointCancel!=nil{s.checkpointCancel();<-s.checkpointDone}
 if err:=s.checkpointErr.Load();err!=nil{return *err}
 return nil
}

 // Allocated WAL bytes can remain large after a complete checkpoint. Avoid
 // redundant checks if no further commits occurred. The auto-checkpoint
 // fallback still handles growth, including changes from other processes.
func checkpointDue(since time.Duration,commits int64,incomplete bool)bool{
 if commits>=32&&since>=4*time.Second{return true}
 return since>=10*time.Second&&(commits>0||incomplete)
}
