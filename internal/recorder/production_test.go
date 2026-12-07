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
