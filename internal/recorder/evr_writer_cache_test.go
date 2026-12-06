package recorder

import (
 "context"
 "database/sql"
 "path/filepath"
 "testing"
)

func TestEVRWriterCacheDoesNotRelaxDurability(t *testing.T){
 ctx:=context.Background()
 s,err:=openEVRStore(filepath.Join(t.TempDir(),"packets.sqlite3"));if err!=nil{t.Fatal(err)};defer s.db.Close()
 err=s.locked(ctx,func(c *sql.Conn)error{
  var cache,sync,foreign,spill,checkpoint int
  for _,v:=range []struct{q string;p *int}{
   {"PRAGMA cache_size",&cache},{"PRAGMA synchronous",&sync},{"PRAGMA foreign_keys",&foreign},{"PRAGMA cache_spill",&spill},{"PRAGMA wal_autocheckpoint",&checkpoint},
  }{if err:=c.QueryRowContext(ctx,v.q).Scan(v.p);err!=nil{return err}}
  if cache != -evrWriterCacheKiB || sync!=2 || foreign!=1 || spill<=0 || checkpoint!=evrAutoCheckpointPages {t.Fatalf("cache=%d synchronous=%d foreign_keys=%d spill=%d autocheckpoint=%d",cache,sync,foreign,spill,checkpoint)}
  return nil
 })
 if err!=nil{t.Fatal(err)}
 if s.slowCommits.Load()!=s.slowCommitCheckpointOverlap.Load()+s.slowCommitNoOverlap.Load(){t.Fatal("slow commit classification mismatch")}
}
