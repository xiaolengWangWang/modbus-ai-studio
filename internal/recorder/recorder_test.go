package recorder

import (
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"modbus-ai-studio/internal/modbus"
	"modbus-ai-studio/internal/transport"
)

func TestPacketConnectionIdentityAndLegacyDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	db, err := sql.Open(driverName, path)
	if err != nil {
		t.Fatal(err)
	}
	legacy := strings.Replace(schema, "connection_id TEXT NOT NULL DEFAULT '',", "", 1)
	if _, err := db.Exec(legacy); err != nil {
		t.Fatal(err)
	}
	db.Close()
	r, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	id, err := r.StartSession(modbus.ModeTCP, "synthetic", 1)
	if err != nil {
		t.Fatal(err)
	}
	p := modbus.Packet{Time: time.Now(), RequestID: 1, Dir: modbus.DirTX, Mode: modbus.ModeTCP}
	json.Unmarshal([]byte(`{"ConnectionID":"synthetic-connection"}`), &p)
	r.Record(id, p)
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	r, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	ps, err := r.PacketsFile(path, id, 10)
	if err != nil || len(ps) != 1 {
		t.Fatalf("recorded packet unavailable: %v", err)
	}
	b, _ := json.Marshal(ps[0])
	if !strings.Contains(string(b), `"ConnectionID":"synthetic-connection"`) {
		t.Error("connection identity was lost while recording or reading")
	}
}

func TestReadLegacyArchiveWithoutMigratingIt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy-readonly.db")
	db, err := sql.Open(driverName, path)
	if err != nil {
		t.Fatal(err)
	}
	legacy := strings.Replace(schema, "connection_id TEXT NOT NULL DEFAULT '',", "", 1)
	if _, err = db.Exec(legacy); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`INSERT INTO sessions(id,started_at,protocol,target,window) VALUES(1,0,'MODBUS_TCP','synthetic',1);
	INSERT INTO packets(session_id,time,request_id,direction,protocol,slave,tx_id,function,address,count,status,rtt_us) VALUES(1,0,1,'TX','MODBUS_TCP',1,1,3,10,2,'SENT',0);`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	r, err := Open(filepath.Join(t.TempDir(), "current.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	packets, err := r.PacketsFile(path, 1, 10)
	if err != nil || len(packets) != 1 || packets[0].ConnectionID != "" || packets[0].Address != 10 {
		t.Fatalf("legacy archive lost data: %v %+v", err, packets)
	}
	db, err = sql.Open(driverName, path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	columns, err := databaseColumns(db, "packets")
	if err != nil {
		t.Fatal(err)
	}
	if columns["connection_id"] {
		t.Error("read-only archive was migrated")
	}
}

// 管理工具能用普通 SQLite 连接读取生成文件，数据库不是自定义格式。
func TestDatabaseFileReadableByIndependentSQLiteConnection(t *testing.T) {
	path := filepath.Join(t.TempDir(), "packets.db")
	r, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	id, err := r.StartSession(modbus.ModeTCP, "192.168.1.10:502", 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Log(id, Event{Kind: EventReadFail, Detail: "兼容性测试"}); err != nil {
		t.Fatal(err)
	}
	header, err := os.ReadFile(path)
	if err != nil || len(header) < 16 || string(header[:16]) != "SQLite format 3\x00" {
		t.Fatalf("应生成标准 SQLite 文件：%v", err)
	}
	db, err := sql.Open(driverName, "file:"+filepath.ToSlash(path)+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var detail string
	if err := db.QueryRow("SELECT detail FROM events WHERE session_id = ?", id).Scan(&detail); err != nil || detail != "兼容性测试" {
		t.Fatalf("管理工具应能在程序运行期间直接读取日志：%s %v", detail, err)
	}
}

func TestRecordAndRead(t *testing.T) {
	path := filepath.Join(t.TempDir(), "packets.db")
	r, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	id, err := r.StartSession(modbus.ModeRTUOverTCP, "192.168.1.20:502", 2)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Truncate(time.Microsecond)
	want := []modbus.Packet{
		{Time: now, RequestID: 7, Dir: modbus.DirTX, Mode: modbus.ModeRTUOverTCP, Slave: 1, Function: 3, Address: 346, Count: 2,
			Raw: []byte{1, 3, 1, 0x5A, 0, 2, 0xE5, 0xE3}, Status: modbus.StatusSent},
		{Time: now.Add(12 * time.Millisecond), RequestID: 7, Dir: modbus.DirRX, Mode: modbus.ModeRTUOverTCP, Slave: 1, Function: 3,
			Address: 346, Count: 2, Raw: []byte{1, 3, 4, 0, 0, 0x41, 0x70, 0x9A, 0x33}, Status: modbus.StatusSuccess, RTT: 12 * time.Millisecond},
		{Time: now.Add(time.Second), RequestID: 8, Dir: modbus.DirRX, Mode: modbus.ModeRTUOverTCP, Slave: 1, Function: 3,
			Address: 600, Count: 4, Status: modbus.StatusTimeout, Err: modbus.ErrTimeout},
	}
	for _, p := range want {
		r.Record(id, p)
	}
	readFail := Event{Kind: EventReadFail, Window: 3, Detail: "窗口 3 · 40601–40604 · 超时：1000 ms 内无响应",
		Analysis: "设备有应答，但约 1100 ms 才到", TX: []byte{1, 3, 2, 0x58, 0, 4, 0xC4, 0x62}}
	for _, e := range []Event{
		readFail,
		{Kind: EventDisconnect, Detail: "发送 Slave 1 03 40347×2 后被设备断开：EOF"},
		{Kind: EventReconnect, Detail: "第 1 次重连成功"},
	} {
		if err := r.Log(id, e); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.EndSession(id); err != nil {
		t.Fatal(err)
	}
	if err := r.Close(); err != nil { // Close 会先写完缓冲
		t.Fatal(err)
	}
	r.Record(id, want[0]) // 关闭后记录不能 panic，只计入丢弃
	if r.Dropped.Load() != 1 {
		t.Errorf("关闭后的记录应计入丢弃，Dropped = %d", r.Dropped.Load())
	}

	r, err = Open(path) // 重新打开，数据还在
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	ss, err := r.Sessions(10)
	if err != nil || len(ss) != 1 || ss[0].Packets != 3 || ss[0].Errors != 1 || ss[0].Target != "192.168.1.20:502" ||
		ss[0].Mode != modbus.ModeRTUOverTCP || ss[0].Window != 2 || ss[0].End.IsZero() || ss[0].Disconnects != 1 || ss[0].Faults != 1 {
		t.Fatalf("会话 %+v %v", ss, err)
	}
	ev, err := r.Events(id)
	if err != nil || len(ev) != 3 || ev[1].Kind != EventDisconnect || ev[2].Detail != "第 1 次重连成功" {
		t.Fatalf("日志 %+v %v", ev, err)
	}
	if e := ev[0]; e.Kind != EventReadFail || e.Window != 3 || e.Analysis != readFail.Analysis || !reflect.DeepEqual(e.TX, readFail.TX) || e.RX != nil {
		t.Errorf("读取失败日志 %+v", e)
	}
	got, err := r.Packets(id, 100)
	if err != nil || len(got) != 3 {
		t.Fatalf("报文 %d 条 %v", len(got), err)
	}
	for i := range want {
		g, w := got[i], want[i]
		if !g.Time.Equal(w.Time) || (g.Err == nil) != (w.Err == nil) {
			t.Errorf("第 %d 条时间或错误不符：%v %v / %v %v", i, g.Time, g.Err, w.Time, w.Err)
		}
		g.Time, w.Time, g.Err, w.Err = time.Time{}, time.Time{}, nil, nil
		if !reflect.DeepEqual(g, w) {
			t.Errorf("第 %d 条：\n%+v\n%+v", i, g, w)
		}
	}
	if got[2].Err.Error() != modbus.ErrTimeout.Error() {
		t.Errorf("错误文字 %q", got[2].Err)
	}
	if last, _ := r.Packets(id, 1); len(last) != 1 || last[0].RequestID != 8 {
		t.Errorf("limit 应取最后的记录：%+v", last)
	}

	// 清理：记录早于截止时间的删掉，空的旧会话一起删
	if err := r.Prune(now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if ss, _ := r.Sessions(10); len(ss) != 0 {
		t.Errorf("清理后应没有会话：%+v", ss)
	}
}

// 队列满时明确拒收新记录，且计入独立拒收计数。
func TestRecordQueueFull(t *testing.T) {
	r := &Recorder{ch: make(chan item, 1)}
	if err := r.Record(1, modbus.Packet{}); err != nil {
		t.Fatal(err)
	}
	if err := r.Record(1, modbus.Packet{}); !errors.Is(err, ErrQueueFull) {
		t.Fatalf("queue full error = %v", err)
	}
	if r.Accepted.Load() != 1 || r.RejectedFull.Load() != 1 || r.Dropped.Load() != 1 {
		t.Fatalf("queue counters accepted=%d rejected=%d dropped=%d", r.Accepted.Load(), r.RejectedFull.Load(), r.Dropped.Load())
	}
}

func TestRecordControlResultReturnsQueueFull(t *testing.T) {
	r := &Recorder{ch: make(chan item)}
	if err := r.RecordControlResult(1, "connection", "group", "failed", "queue full"); !errors.Is(err, ErrQueueFull) {
		t.Fatalf("control result queue full error = %v", err)
	}
	if r.RejectedFull.Load() != 1 { t.Fatalf("rejected_full=%d", r.RejectedFull.Load()) }
}

func TestCaptureQueueFull(t *testing.T) {
	r := &Recorder{ch: make(chan item, 1), captureSlots: make(chan struct{}, 1)}
	p := transport.CaptureRecord{Raw: []byte{1, 2, 3}}
	if err := r.Capture(1, "test", p); err != nil {
		t.Fatal(err)
	}
	if err := r.Capture(1, "test", p); !errors.Is(err, ErrQueueFull) {
		t.Fatalf("capture queue full error = %v", err)
	}
	if r.Accepted.Load() != 1 || r.RejectedFull.Load() != 1 {
		t.Fatalf("capture counters accepted=%d rejected=%d", r.Accepted.Load(), r.RejectedFull.Load())
	}
}

func TestWriteFailureStopsAcceptanceAndReportsUncommitted(t *testing.T) {
	r, err := Open(filepath.Join(t.TempDir(), "failed.sqlite3"))
	if err != nil { t.Fatal(err) }
	id, err := r.StartSession(modbus.ModeTCP, "failure-test", 1)
	if err != nil { t.Fatal(err) }
	if _, err := r.db.Exec("CREATE TRIGGER reject_packets BEFORE INSERT ON packets BEGIN SELECT RAISE(ABORT,'simulated disk failure'); END"); err != nil {
		t.Fatal(err)
	}
	if err := r.Record(id, modbus.Packet{Time: time.Now(), Mode: modbus.ModeTCP, Status: modbus.StatusSent}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for r.LastWriteError() == nil && time.Now().Before(deadline) { time.Sleep(10 * time.Millisecond) }
	if r.LastWriteError() == nil { t.Fatal("writer did not report failure") }
	if err := r.Record(id, modbus.Packet{}); !errors.Is(err, ErrWriteFailed) {
		t.Fatalf("new record after write failure = %v", err)
	}
	if err := r.Close(); err == nil || !strings.Contains(err.Error(), "simulated disk failure") {
		t.Fatalf("close should report retained batch failure: %v", err)
	}
	if r.Accepted.Load() != 1 || r.Committed.Load() != 0 || r.Uncommitted.Load() != 1 || r.RejectedWriteFailed.Load() != 1 {
		t.Fatalf("accepted=%d committed=%d uncommitted=%d rejected_failed=%d",
			r.Accepted.Load(), r.Committed.Load(), r.Uncommitted.Load(), r.RejectedWriteFailed.Load())
	}
}

func TestCloseDrainAccountsForEveryAcceptedRecord(t *testing.T) {
	r, err := Open(filepath.Join(t.TempDir(), "drain.sqlite3"))
	if err != nil { t.Fatal(err) }
	id, err := r.StartSession(modbus.ModeTCP, "drain-test", 1)
	if err != nil { t.Fatal(err) }
	const count = 250
	for i := range count {
		if err := r.Record(id, modbus.Packet{Time: time.Now(), RequestID: uint64(i+1), Mode: modbus.ModeTCP, Status: modbus.StatusSent}); err != nil {
			t.Fatalf("record %d: %v", i, err)
		}
	}
	if err := r.Close(); err != nil { t.Fatal(err) }
	if got := r.Accepted.Load(); got != count { t.Fatalf("accepted=%d want=%d", got, count) }
	if got := r.Committed.Load(); got != count { t.Fatalf("committed=%d want=%d", got, count) }
	if got := r.Uncommitted.Load(); got != 0 { t.Fatalf("uncommitted=%d want=0", got) }
}

func TestOpenError(t *testing.T) {
	if _, err := Open(filepath.Join(t.TempDir(), "no", "such", "dir", "p.db")); err == nil {
		t.Error("目录不存在应报错")
	} else if errors.Unwrap(err) == nil {
		t.Errorf("错误应包含原因：%v", err)
	}
}

// 旧版本的库没有日志的分析和原始报文列，打开时自动补上，原有记录保留。
func TestMigrateOldEvents(t *testing.T) {
	path := filepath.Join(t.TempDir(), "packets.db")
	db, err := sql.Open(driverName, path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE sessions (id INTEGER PRIMARY KEY, started_at INTEGER NOT NULL, ended_at INTEGER,
		protocol TEXT NOT NULL, target TEXT NOT NULL, window INTEGER NOT NULL);
		CREATE TABLE events (id INTEGER PRIMARY KEY, session_id INTEGER NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
		time INTEGER NOT NULL, kind TEXT NOT NULL, detail TEXT NOT NULL);
		INSERT INTO sessions VALUES (1, 1, NULL, 'MODBUS_TCP', '10.0.0.1:502', 1);
		INSERT INTO events VALUES (1, 1, 2, 'DISCONNECT', '旧记录');`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	r, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if err := r.Log(1, Event{Kind: EventConnectFail, Detail: "重连失败", Analysis: "连接被拒绝"}); err != nil {
		t.Fatal(err)
	}
	ev, err := r.Events(1)
	if err != nil || len(ev) != 2 || ev[0].Detail != "旧记录" || ev[0].Analysis != "" || ev[1].Analysis != "连接被拒绝" {
		t.Fatalf("%+v %v", ev, err)
	}
}

// 本进程里开始、还没结束的会话是“进行中”；结束后不是。
func TestRunningSessions(t *testing.T) {
	r, err := Open(filepath.Join(t.TempDir(), "packets.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	id, err := r.StartSession(modbus.ModeTCP, "10.0.0.1:502", 1)
	if err != nil || !r.Running(id) {
		t.Fatalf("开始后应为进行中：%v %v", r.Running(id), err)
	}
	if err := r.EndSession(id); err != nil || r.Running(id) {
		t.Errorf("结束后不应再是进行中：%v %v", r.Running(id), err)
	}
}

func TestRecorderReadPoolProfilesAndRotation(t *testing.T) {
	r, err := Open(filepath.Join(t.TempDir(), "packets.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	if r.db == r.readDB {
		t.Fatal("writer and reader must use separate database handles")
	}
	if maxOpen := r.readDB.Stats().MaxOpenConnections; maxOpen < 1 || maxOpen > 4 {
		t.Fatalf("desktop reader max connections = %d, want 1..4", maxOpen)
	}
	var queryOnly int
	if err := r.readDB.QueryRow("PRAGMA query_only").Scan(&queryOnly); err != nil || queryOnly != 1 {
		t.Fatalf("desktop reader query_only = %d, err=%v", queryOnly, err)
	}
	if _, err := r.readDB.Exec("INSERT INTO sessions(id,started_at,protocol,target,window) VALUES(999,0,'MODBUS_TCP','readonly',1)"); err == nil {
		t.Fatal("read-only recorder pool unexpectedly accepted a write")
	}
	id, err := r.StartSession(modbus.ModeTCP, "127.0.0.1:502", 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Log(id, Event{Kind: EventReadFail, Detail: "read pool visibility"}); err != nil {
		t.Fatal(err)
	}
	events, err := r.Events(id)
	if err != nil || len(events) != 1 || events[0].Detail != "read pool visibility" {
		t.Fatalf("read pool did not observe committed event: %+v, %v", events, err)
	}

	oldPath := r.Path()
	r.dbMu.Lock()
	err = r.rotateLocked()
	newPath := r.path
	r.dbMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if newPath == oldPath {
		t.Fatal("rotation did not switch the active volume")
	}
	if err := r.readDB.QueryRow("PRAGMA query_only").Scan(&queryOnly); err != nil || queryOnly != 1 {
		t.Fatalf("rotated reader query_only = %d, err=%v", queryOnly, err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}

	web, err := OpenDaily(filepath.Join(t.TempDir(), "web"))
	if err != nil {
		t.Fatal(err)
	}
	defer web.Close()
	if maxOpen := web.readDB.Stats().MaxOpenConnections; maxOpen < 1 || maxOpen > 8 {
		t.Fatalf("web reader max connections = %d, want 1..8", maxOpen)
	}
	if err := web.readDB.QueryRow("PRAGMA query_only").Scan(&queryOnly); err != nil || queryOnly != 1 {
		t.Fatalf("web reader query_only = %d, err=%v", queryOnly, err)
	}
}

func TestRecorderReadPoolDoesNotBlockWrites(t *testing.T) {
	r, err := Open(filepath.Join(t.TempDir(), "packets.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()

	r.readMu.RLock()
	done := make(chan error, 1)
	go func() {
		_, err := r.StartSession(modbus.ModeTCP, "127.0.0.1:502", 1)
		done <- err
	}()
	select {
	case err := <-done:
		r.readMu.RUnlock()
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		r.readMu.RUnlock()
		t.Fatal("writer was blocked by a read-pool query lock")
	}
}
