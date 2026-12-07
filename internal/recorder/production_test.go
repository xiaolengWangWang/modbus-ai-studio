package recorder

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

func TestProductionRejectsOldExplicitDatabase(t *testing.T){
	dir:=t.TempDir();path:=filepath.Join(dir,"packets.sqlite3")
	db,err:=sql.Open(driverName,writeDSN(path));if err!=nil{t.Fatal(err)}
	if _,err:=db.Exec("CREATE TABLE old_data(value TEXT); INSERT INTO old_data VALUES('keep')");err!=nil{t.Fatal(err)}
	if err:=db.Close();err!=nil{t.Fatal(err)}
	before,err:=os.ReadFile(path);if err!=nil{t.Fatal(err)}
	r,err:=OpenProduction(path)
	if r!=nil{r.Close();t.Fatal("old database opened")}
	if err==nil{t.Fatal("old database accepted")}
	after,err:=os.ReadFile(path);if err!=nil||string(before)!=string(after){t.Fatal("old database changed")}
}

func TestProductionDailyRejectsOldNumberedVolume(t *testing.T){
	dir:=t.TempDir()
	path:=filepath.Join(dir,"packets-"+today()+"-001.sqlite3")
	db,err:=sql.Open(driverName,writeDSN(path));if err!=nil{t.Fatal(err)}
	if _,err:=db.Exec("CREATE TABLE old_data(value TEXT); INSERT INTO old_data VALUES('keep')");err!=nil{db.Close();t.Fatal(err)}
	if err:=db.Close();err!=nil{t.Fatal(err)}
	before,err:=os.ReadFile(path);if err!=nil{t.Fatal(err)}
	r,err:=OpenProductionDaily(dir)
	if r!=nil{r.Close();t.Fatal("old daily database opened")}
	if err==nil{t.Fatal("old daily database accepted")}
	after,err:=os.ReadFile(path);if err!=nil||string(before)!=string(after){t.Fatal("old daily database changed")}
}

func TestProductionDailyCanReopenCurrentVolume(t *testing.T){
	dir:=t.TempDir()
	r,err:=OpenProductionDaily(dir);if err!=nil{t.Fatal(err)}
	path:=r.Path()
	if err:=r.Close();err!=nil{t.Fatal(err)}
	r,err=OpenProductionDaily(dir);if err!=nil{t.Fatal(err)}
	defer r.Close()
	if r.Path()!=path{t.Fatal("current daily volume was not reopened")}
}

func TestProductionRejectsDirectoryAsDatabase(t *testing.T){
	dir:=t.TempDir()
	path:=filepath.Join(dir,"packets.sqlite3")
	if err:=os.Mkdir(path,0700);err!=nil{t.Fatal(err)}
	r,err:=OpenProduction(path)
	if r!=nil{r.Close();t.Fatal("directory accepted as database")}
	if err==nil{t.Fatal("unsafe database target accepted")}
}
