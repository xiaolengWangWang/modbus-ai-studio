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

func TestProductionSkipsInterruptedCatalogCandidate(t *testing.T) {
	for _, daily := range []bool{false, true} {
		name := "explicit"
		if daily {
			name = "daily"
		}
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			open := func() (*Recorder, error) {
				if daily {
					return OpenProductionDaily(dir)
				}
				return OpenProduction(filepath.Join(dir, "packets.sqlite3"))
			}
			r, err := open()
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			published := r.Path()
			candidate, err := r.reserveFile()
			if err != nil {
				t.Fatal(err)
			}

			// Simulate interruption after the base schema commits but before
			// the live projection and identity tables are initialized.
			db, err := sql.Open(driverName, writeDSN(candidate))
			if err != nil {
				t.Fatal(err)
			}
			_, err = db.Exec("CREATE TABLE sessions(id INTEGER PRIMARY KEY); CREATE TABLE packets(id INTEGER PRIMARY KEY)")
			if closeErr := db.Close(); err != nil || closeErr != nil {
				t.Fatalf("prepare interrupted candidate: %v, %v", err, closeErr)
			}
			before, err := os.ReadFile(candidate)
			if err != nil {
				t.Fatal(err)
			}
			if err := r.Close(); err != nil {
				t.Fatal(err)
			}
			reopened, err := open()
			if err != nil {
				t.Fatal(err)
			}
			defer reopened.Close()
			if reopened.Path() != published {
				t.Fatalf("opened %s; expected published volume %s", reopened.Path(), published)
			}
			after, err := os.ReadFile(candidate)
			if err != nil || string(before) != string(after) {
				t.Fatalf("interrupted candidate was modified: %v", err)
			}
		})
	}
}
