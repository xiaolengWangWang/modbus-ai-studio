package update
import ("os"; "path/filepath"; "testing")
func TestAuditCleanupPreservesRecoveryAndUnrelatedBackup(t *testing.T) {
 dir := t.TempDir()
 for _, name := range []string{"notes.old", mainExe+oldSuffix} { if err:=os.WriteFile(filepath.Join(dir,name),[]byte("keep"),0600);err!=nil{t.Fatal(err)} }
 cleanupDir(dir)
 for _, name := range []string{"notes.old", mainExe+oldSuffix} { if _,err:=os.Stat(filepath.Join(dir,name));err!=nil{t.Fatal(err)} }
}

func TestAuditCleanupRespectsEditionCompatFiles(t *testing.T) {
 dir := t.TempDir()
 all := append([]string{mainExe}, windowsCompatFiles...)
 for _, name := range all {
  if err := os.WriteFile(filepath.Join(dir, name), []byte("cur"), 0600); err != nil {
   t.Fatal(err)
  }
  if err := os.WriteFile(filepath.Join(dir, name+oldSuffix), []byte("old"), 0600); err != nil {
   t.Fatal(err)
  }
 }

 cleanupDirForEdition(dir, false)
 if _, err := os.Stat(filepath.Join(dir, mainExe+oldSuffix)); !os.IsNotExist(err) {
  t.Fatalf("standard edition cleanup did not remove %s%s: %v", mainExe, oldSuffix, err)
 }
 for _, name := range windowsCompatFiles {
  if _, err := os.Stat(filepath.Join(dir, name+oldSuffix)); err != nil {
   t.Fatalf("standard edition cleanup removed compat backup %s%s: %v", name, oldSuffix, err)
  }
 }

 cleanupDirForEdition(dir, true)
 for _, name := range windowsCompatFiles {
  if _, err := os.Stat(filepath.Join(dir, name+oldSuffix)); !os.IsNotExist(err) {
   t.Fatalf("compat edition cleanup did not remove %s%s: %v", name, oldSuffix, err)
  }
 }
}
