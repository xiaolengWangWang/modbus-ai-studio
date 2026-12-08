package update

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAuditInstallExclusionAndBackup(t *testing.T){
	dir:=t.TempDir()
	pkg:=filepath.Join(t.TempDir(),"p.zip")
	writeZip(t,pkg,map[string]string{"root/"+mainExe:"new"})
	target:=filepath.Join(dir,mainExe)
	if err:=os.WriteFile(target,[]byte("current"),0600);err!=nil{t.Fatal(err)}
	release,err:=acquireInstallLock(dir);if err!=nil{t.Fatal(err)}
	if _,err:=installZip(pkg,dir);err==nil{t.Fatal("concurrent installer accepted")}
	release()
	if err:=os.WriteFile(target+oldSuffix,[]byte("recovery"),0600);err!=nil{t.Fatal(err)}
	if _,err:=installZip(pkg,dir);err==nil{t.Fatal("existing backup overwritten")}
	if got:=readFile(t,target+oldSuffix);got!="recovery"{t.Fatal("backup changed")}
	if err:=os.Remove(target);err!=nil{t.Fatal(err)}
	if _,err:=installZip(pkg,dir);err==nil{t.Fatal("missing target concealed")}
	if _,err:=os.Stat(target);!os.IsNotExist(err){t.Fatal("target unexpectedly created")}
}

func TestAuditModbusPackageAllowlist(t *testing.T){
	dir:=t.TempDir();pkg:=filepath.Join(t.TempDir(),"p.zip")
	writeZip(t,pkg,map[string]string{"root/"+mainExe:"new","root/workspace.json":"overwrite"})
	if _,err:=installZip(pkg,dir);err==nil{t.Fatal("unexpected file accepted")}
	if _,err:=os.Stat(filepath.Join(dir,"workspace.json"));!os.IsNotExist(err){t.Fatal("unexpected file extracted")}
}
