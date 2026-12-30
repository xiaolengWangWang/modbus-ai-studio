package recorder

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

func TestAIUpgradeAndHistory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open(driverName, path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(schema); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("INSERT INTO sessions VALUES(7,1,2,'MODBUS_TCP','old',1); INSERT INTO events(session_id,time,kind,detail) VALUES(7,1,'READ_FAIL','kept')"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if records, err := new(Recorder).AIHistoryFile(path, 7); err != nil || len(records) != 0 {
		t.Fatal("read-only legacy lookup", records, err)
	}
	r, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	check := func(q string, want int) {
		t.Helper()
		var n int
		if err := r.db.QueryRow(q).Scan(&n); err != nil || n != want {
			t.Fatalf("%s: %d %v", q, n, err)
		}
	}
	if err = migrate(r.db); err != nil {
		t.Fatal(err)
	}
	check("SELECT count(*) FROM schema_migrations WHERE version=2026123001", 1)
	check("SELECT count(*) FROM events WHERE detail='kept'", 1)
	start := time.Now()
	run := AIRun{ID: "abc", Connection: "conn", Session: 7, Started: start, Status: "running", From: 1, To: 1, Function: 3, Start: 0, End: 31, Grant: &AIGrant{6, 5, start.Add(time.Minute)}}
	a := 0
	op := AIOperation{Tool: "search", Local: true, Step: 1, Started: start, Status: "running", Slave: 1, Function: 3, Address: &a, Quantity: 16}
	if err = r.RecordAI(run, &op); err != nil {
		t.Fatal(err)
	}
	op.Requests = []uint64{12, 12}
	op.Status = "completed"
	op.Finished = time.Now()
	if err = r.RecordAI(run, &op); err == nil {
		t.Fatal("duplicate request accepted")
	}
	check("SELECT count(*) FROM ai_operation_history WHERE status='running' AND read_requests=0", 1)
	op.Requests = []uint64{12, 16}
	if err = r.RecordAI(run, &op); err != nil {
		t.Fatal(err)
	}
	check("SELECT count(*) FROM ai_operation_history WHERE address=0 AND local=1 AND read_requests=2", 1)
	run.Status = "cancelled"
	run.Finished = time.Now()
	if err = r.RecordAI(run, nil); err != nil {
		t.Fatal(err)
	}
	if err = r.RecordAI(run, nil); err == nil {
		t.Fatal("rewrote finished run")
	}
	if err = r.Prune(start.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	check("SELECT count(*) FROM ai_operation_history WHERE run_status='cancelled'", 1)
	if records, err := r.AIHistoryFile(path, 8); err != nil || len(records) != 0 {
		t.Fatal("unrelated session", records, err)
	}
	if err = r.Prune(time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"ai_runs", "ai_operations", "ai_operation_requests"} {
		check("SELECT count(*) FROM "+table, 0)
	}
}
func TestAIRecordsRotate(t *testing.T) {
	r, err := Open(filepath.Join(t.TempDir(), "trace.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	id, err := r.StartSession("MODBUS_TCP", "test", 1)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	run := AIRun{ID: "rotated", Connection: "conn", Session: id, Started: now, Status: "running", From: 1, To: 1, Function: 3, End: 31}
	op := AIOperation{Step: 1, Tool: "probe", Started: now, Status: "running"}
	if err := r.RecordAI(run, &op); err != nil {
		t.Fatal(err)
	}
	r.dbMu.Lock()
	err = r.rotateLocked()
	r.dbMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	op.Finished = time.Now()
	op.Status = "completed"
	op.Requests = []uint64{3}
	if err = r.RecordAI(run, &op); err != nil {
		t.Fatal(err)
	}
	var got int
	if err = r.db.QueryRow("SELECT read_requests FROM ai_operation_history WHERE run_id='rotated' AND status='completed'").Scan(&got); err != nil || got != 1 {
		t.Fatal(got, err)
	}
}
