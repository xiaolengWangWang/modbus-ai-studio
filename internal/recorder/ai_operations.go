package recorder

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Each rotated database is self-contained. An operation may start in one
// volume and finish in another; merge by run_id and step_no, preferring
// finished rows. Never mark a missing finish as successful.
const aiMigration = 2026123001
const aiSchema = `
CREATE TABLE IF NOT EXISTS ai_runs (
 run_id TEXT PRIMARY KEY,
 session_id INTEGER NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
 connection_id TEXT NOT NULL,
 started_at INTEGER NOT NULL, finished_at INTEGER,
 status TEXT NOT NULL CHECK(status IN ('running','completed','failed','cancelled','timeout')),
 first_slave INTEGER NOT NULL CHECK(first_slave BETWEEN 1 AND 255),
 last_slave INTEGER NOT NULL CHECK(last_slave BETWEEN first_slave AND 255),
 function INTEGER NOT NULL CHECK(function BETWEEN 1 AND 4),
 first_offset INTEGER NOT NULL CHECK(first_offset BETWEEN 0 AND 65535),
 last_offset INTEGER NOT NULL CHECK(last_offset BETWEEN first_offset AND 65535),
 allow_values INTEGER NOT NULL CHECK(allow_values IN (0,1)),
 grant_function INTEGER, grant_offset INTEGER, grant_until INTEGER,
 CHECK((grant_function IS NULL AND grant_offset IS NULL AND grant_until IS NULL) OR
       (grant_function IS NOT NULL AND grant_offset IS NOT NULL AND grant_until IS NOT NULL AND
       first_slave=last_slave AND ((function=1 AND grant_function=5) OR (function=3 AND grant_function=6))
       AND grant_offset BETWEEN first_offset AND last_offset)),
 CHECK((status='running')=(finished_at IS NULL))
) STRICT;
CREATE INDEX IF NOT EXISTS ai_runs_session ON ai_runs(session_id,started_at DESC);
CREATE TABLE IF NOT EXISTS ai_operations (
 run_id TEXT NOT NULL REFERENCES ai_runs(run_id) ON DELETE CASCADE,
 step_no INTEGER NOT NULL CHECK(step_no>0),
 local INTEGER NOT NULL CHECK(local IN (0,1)),
 tool TEXT NOT NULL CHECK(tool IN ('read','search','stations','locate','verify','probe','decode','compare','watch','find','changes','panel','apply')),
 started_at INTEGER NOT NULL, finished_at INTEGER,
 status TEXT NOT NULL CHECK(status IN ('running','completed','failed','cancelled','timeout')),
 slave INTEGER, function INTEGER, address INTEGER, quantity INTEGER,
 control_group TEXT, verdict TEXT,
 PRIMARY KEY(run_id,step_no),
 CHECK((status='running')=(finished_at IS NULL)),
 CHECK(tool='apply' OR (control_group IS NULL AND verdict IS NULL))
) STRICT;
CREATE INDEX IF NOT EXISTS ai_operations_group ON ai_operations(control_group) WHERE control_group IS NOT NULL;
CREATE TABLE IF NOT EXISTS ai_operation_requests (
 run_id TEXT NOT NULL, step_no INTEGER NOT NULL,
 request_id INTEGER NOT NULL CHECK(request_id>0),
 PRIMARY KEY(run_id,step_no,request_id),
 FOREIGN KEY(run_id,step_no) REFERENCES ai_operations(run_id,step_no) ON DELETE CASCADE
) STRICT;
CREATE VIEW IF NOT EXISTS ai_operation_history AS
 SELECT r.session_id,r.connection_id,r.run_id,r.status AS run_status,r.started_at AS run_started,
        o.step_no,o.local,o.tool,o.started_at,o.finished_at,o.status,o.slave,o.function,o.address,o.quantity,
        o.control_group,o.verdict,
        (SELECT COUNT(*) FROM ai_operation_requests q WHERE q.run_id=o.run_id AND q.step_no=o.step_no) AS read_requests
 FROM ai_runs r LEFT JOIN ai_operations o USING(run_id);
CREATE INDEX IF NOT EXISTS ai_requests_lookup ON ai_operation_requests(request_id,run_id);
`

func migrateAI(ctx context.Context, conn *sql.Conn) error {
	if _, err := conn.ExecContext(ctx, aiSchema); err != nil {
		return err
	}
	_, err := conn.ExecContext(ctx, "INSERT OR IGNORE INTO schema_migrations(version,applied_at) VALUES(?,?)", aiMigration, time.Now().UnixMilli())
	return err
}

// No free-form model input, API keys, raw process values or packets are stored.
type AIRun struct {
	ID, Connection                 string
	Session                        int64
	Started, Finished              time.Time
	Status                         string
	From, To, Function, Start, End int
	Values                         bool
	Grant                          *AIGrant
}
type AIGrant struct {
	Function, Offset int
	Until            time.Time
}
type AIOperation struct {
	Local             bool
	Step              int
	Tool, Status      string
	Started, Finished time.Time
	Slave, Function   int
	Address           *int
	Quantity          int
	Group, Verdict    string
	Requests          []uint64
}

func aiMillis(v time.Time) any {
	if v.IsZero() {
		return nil
	}
	return v.UnixMilli()
}

// RecordAI writes once at each operation boundary, not per wire frame.
// Store the run header on each change so rotation never leaves orphan steps.
func (r *Recorder) RecordAI(run AIRun, op *AIOperation) error {
	if run.Session == 0 || run.ID == "" || run.Connection == "" || run.Started.IsZero() {
		return errors.New("AI 调试缺少会话标识")
	}
	r.dbMu.Lock()
	defer r.dbMu.Unlock()
	if err := r.checkOpen(); err != nil {
		return err
	}
	return r.writeLocked(func() error {
		if err := r.ensureSessionLocked(run.Session); err != nil {
			return err
		}
		tx, err := r.db.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		var fn, off, until any
		if g := run.Grant; g != nil {
			fn, off, until = g.Function, g.Offset, aiMillis(g.Until)
		}
		res, err := tx.Exec(`INSERT INTO ai_runs(run_id,session_id,connection_id,started_at,finished_at,status,
 first_slave,last_slave,function,first_offset,last_offset,allow_values,grant_function,grant_offset,grant_until)
 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
 ON CONFLICT(run_id) DO UPDATE SET status=excluded.status,finished_at=excluded.finished_at
 WHERE ai_runs.session_id=excluded.session_id AND ai_runs.connection_id=excluded.connection_id AND ai_runs.finished_at IS NULL`,
			run.ID, run.Session, run.Connection, aiMillis(run.Started), aiMillis(run.Finished), run.Status,
			run.From, run.To, run.Function, run.Start, run.End, run.Values, fn, off, until)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return errors.New("AI 调试会话冲突或已结束")
		}
		if op != nil {
			res, err = tx.Exec(`INSERT INTO ai_operations(run_id,step_no,local,tool,started_at,finished_at,status,slave,function,address,quantity,control_group,verdict)
 VALUES(?,?,?,?,?,?,?,NULLIF(?,0),NULLIF(?,0),?,NULLIF(?,0),NULLIF(?,''),NULLIF(?,''))
 ON CONFLICT(run_id,step_no) DO UPDATE SET finished_at=excluded.finished_at,status=excluded.status,control_group=excluded.control_group,verdict=excluded.verdict
 WHERE ai_operations.finished_at IS NULL AND ai_operations.tool=excluded.tool`,
				run.ID, op.Step, op.Local, op.Tool, aiMillis(op.Started), aiMillis(op.Finished), op.Status, op.Slave, op.Function, op.Address, op.Quantity, op.Group, op.Verdict)
			if err != nil {
				return err
			}
			if n, err := res.RowsAffected(); err != nil || n != 1 {
				return errors.New("AI 操作步骤冲突或已结束")
			}
			if len(op.Requests) > 0 {
				stmt, err := tx.Prepare("INSERT INTO ai_operation_requests(run_id,step_no,request_id) VALUES(?,?,?)")
				if err != nil {
					return err
				}
				defer stmt.Close()
				for _, id := range op.Requests {
					if _, err = stmt.Exec(run.ID, op.Step, id); err != nil {
						return err
					}
				}
			}
		}
		return tx.Commit()
	})
}

// AIHistoryFile reads only the selected connection in one volume. Older,
// read-only volumes must not be migrated just to display packet history.
type AIHistoryRow struct {
	RunID, Connection, RunStatus, Tool, Status, Verdict, Group, RequestIDs string
	Step, From, To, Function, Start, End, Slave, Address, Quantity         int
	Started                                                                int64
	Local                                                                  bool
}

func (r *Recorder) AIHistoryFile(path string, session int64) ([]AIHistoryRow, error) {
	db, err := readDatabase(path)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	var present int
	if err = db.QueryRow("SELECT count(*) FROM sqlite_master WHERE type='table' AND name='ai_runs'").Scan(&present); err != nil || present == 0 {
		return nil, err
	}
	rows, err := db.Query(`WITH recent AS (
 SELECT * FROM ai_runs WHERE session_id=? ORDER BY started_at DESC, run_id DESC LIMIT 50)
 SELECT r.run_id,r.connection_id,r.status,r.first_slave,r.last_slave,r.first_offset,r.last_offset,
 COALESCE(o.started_at,r.started_at),COALESCE(o.step_no,0),COALESCE(o.local,0),COALESCE(o.tool,''),COALESCE(o.status,''),
 COALESCE(o.slave,0),COALESCE(o.function,r.function),COALESCE(o.address,-1),COALESCE(o.quantity,0),
 COALESCE(o.verdict,''),COALESCE(o.control_group,''),
 COALESCE((SELECT group_concat(q.request_id,',') FROM ai_operation_requests q WHERE q.run_id=r.run_id AND q.step_no=o.step_no),'')
 FROM recent r LEFT JOIN ai_operations o USING(run_id)
 ORDER BY r.started_at DESC,r.run_id DESC,o.step_no LIMIT 300`, session)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AIHistoryRow
	for rows.Next() {
		var x AIHistoryRow
		if err = rows.Scan(&x.RunID, &x.Connection, &x.RunStatus, &x.From, &x.To, &x.Start, &x.End, &x.Started, &x.Step, &x.Local, &x.Tool, &x.Status, &x.Slave, &x.Function, &x.Address, &x.Quantity, &x.Verdict, &x.Group, &x.RequestIDs); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}
