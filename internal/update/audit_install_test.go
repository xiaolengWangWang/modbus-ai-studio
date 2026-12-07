package update
import ("os"; "path/filepath"; "testing")
func TestAuditCleanupPreservesRecoveryAndUnrelatedBackup(t *testing.T) {
 dir := t.TempDir()
 for _, name := range []string{"notes.old", mainExe+oldSuffix} { if err:=os.WriteFile(filepath.Join(dir,name),[]byte("keep"),0600);err!=nil{t.Fatal(err)} }
 cleanupDir(dir)
 for _, name := range []string{"notes.old", mainExe+oldSuffix} { if _,err:=os.Stat(filepath.Join(dir,name));err!=nil{t.Fatal(err)} }
}
