// Package recorder 是 Packet Recorder 的 SQLite 一侧：把每次连接（会话）和全部收发记录存进本机数据库，
// 供事后查看（设计文档 14.3）。表里的 status、protocol 取值与 modbus.Status、modbus.Mode 一致。
package recorder

import (
	"bytes"
	"context"
	"database/sql"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"modbus-ai-studio/internal/modbus"
)

const packetFields = `(
	id         INTEGER PRIMARY KEY,
	session_id INTEGER NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
	time       INTEGER NOT NULL, -- Unix 微秒
	request_id INTEGER NOT NULL, -- 同一请求的 TX 行和结果行相同
	direction  TEXT    NOT NULL, -- TX / RX
	protocol   TEXT    NOT NULL,
	slave      INTEGER NOT NULL,
	tx_id      INTEGER NOT NULL, -- 仅 Modbus TCP
	function   INTEGER NOT NULL,
	address    INTEGER NOT NULL,
	count      INTEGER NOT NULL,
	raw        BLOB,             -- 超时等没有收到字节的结果行为空
	raw_codec  INTEGER NOT NULL DEFAULT 0,
	status     TEXT    NOT NULL, -- SENT、SUCCESS、TIMEOUT、EXCEPTION、CRC_ERROR、LATE_RESPONSE ……
	rtt_us     INTEGER NOT NULL, -- 仅结果行
	connection_id TEXT NOT NULL DEFAULT '',
	error      TEXT`

const schema = `
CREATE TABLE IF NOT EXISTS sessions (
	id         INTEGER PRIMARY KEY,
	started_at INTEGER NOT NULL, -- Unix 毫秒
	ended_at   INTEGER,          -- 断开时间；NULL 表示没有正常断开
	protocol   TEXT    NOT NULL, -- MODBUS_TCP、RTU_OVER_TCP、ASCII_OVER_TCP、MODBUS_RTU、MODBUS_ASCII
	target     TEXT    NOT NULL, -- IP:端口，或串口和参数
	window     INTEGER NOT NULL  -- 主窗口编号
);
CREATE TABLE IF NOT EXISTS packets ` + packetFields + `
);
CREATE TABLE IF NOT EXISTS control_packets ` + packetFields + `,
 control_group TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS control_packets_session ON control_packets(session_id,id);
CREATE INDEX IF NOT EXISTS control_packets_time ON control_packets(time);
CREATE TABLE IF NOT EXISTS events (
	id         INTEGER PRIMARY KEY,
	session_id INTEGER NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
	time       INTEGER NOT NULL, -- Unix 毫秒
	kind       TEXT    NOT NULL, -- CONNECT_FAIL、READ_FAIL、READ_OK、DISCONNECT、RECONNECT
	detail     TEXT    NOT NULL, -- 一行结论
	window     INTEGER NOT NULL DEFAULT 0,  -- 读取窗口编号，与连接有关的为 0
	analysis   TEXT    NOT NULL DEFAULT '', -- 原因分析和原始报文的逐字段解析
	tx         BLOB,                        -- 出错请求的原始报文
	data_codec INTEGER NOT NULL DEFAULT 0,
	rx         BLOB                         -- 收到的原始响应，超时为空
);
CREATE TABLE IF NOT EXISTS anomalies (
	id            INTEGER PRIMARY KEY,
	session_id    INTEGER NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
	time          INTEGER NOT NULL, -- 异常那一行的时间，Unix 微秒
	request_id    INTEGER NOT NULL,
	connection_id TEXT    NOT NULL DEFAULT '',
	direction     TEXT    NOT NULL, -- 异常那一行的方向：多为 RX；发送失败为 TX
	protocol      TEXT    NOT NULL,
	slave         INTEGER NOT NULL,
	tx_id         INTEGER NOT NULL,
	function      INTEGER NOT NULL,
	address       INTEGER NOT NULL,
	count         INTEGER NOT NULL,
	status        TEXT    NOT NULL, -- TIMEOUT、EXCEPTION、NONSTANDARD、UNEXPECTED、LATE_RESPONSE、CRC_ERROR ……，不含 CANCELLED
	error         TEXT,
	rtt_us        INTEGER NOT NULL,
	tx_time       INTEGER,          -- 同一请求发送的时间，Unix 微秒；没有记录到时为 NULL
	tx_raw        BLOB,             -- 同一请求发出的原始请求帧
	is_control    INTEGER NOT NULL DEFAULT 0,
	rx_raw        BLOB              -- 异常那一行收到的原始字节；超时为空
);
CREATE TABLE IF NOT EXISTS capture_blocks (
	id INTEGER PRIMARY KEY,
	session_id INTEGER NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
	connection_id TEXT NOT NULL,
	first_ns INTEGER NOT NULL, last_ns INTEGER NOT NULL,
	record_count INTEGER NOT NULL, codec INTEGER NOT NULL, data BLOB NOT NULL
);
CREATE INDEX IF NOT EXISTS capture_blocks_session ON capture_blocks(session_id, id);
CREATE INDEX IF NOT EXISTS sessions_recent ON sessions(started_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS packets_session ON packets(session_id, id);
CREATE INDEX IF NOT EXISTS packets_time ON packets(time);
CREATE INDEX IF NOT EXISTS events_session ON events(session_id, id);
CREATE INDEX IF NOT EXISTS anomalies_session ON anomalies(session_id, id);
CREATE INDEX IF NOT EXISTS anomalies_time ON anomalies(time);
` + controlSchema

// abnormal 表示这一行要另存进 anomalies：状态不是正常发送或正常响应。取消是断开或停止造成的，不算异常数据。
func abnormal(s modbus.Status) bool {
	return s != modbus.StatusSent && s != modbus.StatusSuccess && s != modbus.StatusCancelled
}

// txKey 找到异常行对应的发送帧：同一会话、同一连接代次里 RequestID 相同。
type txKey struct {
	session    int64
	connection string
	request    uint64
}

type sentFrame struct {
	time int64
	raw  []byte
}

// txFrames 记住最近发出的请求帧，供异常行配对。分两代保存，新一代满了就丢掉更旧的一代，
// 内存有界；请求和它的结果一般在同一批或相邻一批写入。只由写入 goroutine 使用。
type txFrames struct{ cur, prev map[txKey]sentFrame }

func (t *txFrames) put(k txKey, f sentFrame) {
	if t.cur == nil || len(t.cur) >= 1024 {
		t.prev, t.cur = t.cur, make(map[txKey]sentFrame)
	}
	t.cur[k] = f
}

func (t *txFrames) get(k txKey) (sentFrame, bool) {
	if f, ok := t.cur[k]; ok {
		return f, ok
	}
	f, ok := t.prev[k]
	return f, ok
}

type item struct {
	session       int64
	p             modbus.Packet
	capture       *queuedCapture
	controlResult *controlResult
	evidenceUID EvidenceUID
}

// ErrClosed indicates a synchronous write attempted after recording stopped.
var (
	ErrClosed = errors.New("报文记录已关闭")
	ErrQueueFull = errors.New("报文记录队列已满，本条记录未接收")
	ErrWriteFailed = errors.New("报文记录写入失败，已停止接收新记录")
	ErrCommitOutcomeUnknown = errors.New("报文记录提交结果不确定")
)

// Recorder 写入是异步的：队列默认 8192 条（网络捕获独立限制 4096 条），后台每 150 ms 或满 500 条批量写一次事务。
// 队列满时明确拒收新记录，调用方可区分队满与关闭。
type Recorder struct {
	db           *sql.DB
	readDB       *sql.DB // bounded read-only pool for the active volume
	dbMu         sync.RWMutex // serializes writes and protects the active path during rotation
	readMu       sync.RWMutex // protects the active read-only pool while queries run and rotation swaps it
	root         string
	path         string
	daily        bool                    // 按天分文件，见 OpenDaily
	sessions     map[int64]sessionRecord // metadata for queued packets across file boundaries
	mu           sync.RWMutex            // 保护 closed，Close 之后的 Record 直接丢弃
	closed       atomic.Bool
	ch           chan item
	done         chan struct{}
	closeOnce    sync.Once
	closeErr     error
	rotationCleanupErr error // guarded by dbMu; old-volume close failures after successful switch
	rotationPending chan rotationCleanupResult // guarded by dbMu, max one detached volume
	rotationPrepareNS,rotationPublishNS,rotationWaitNS,rotationOldCleanupNS,maxRotationOldCleanupNS atomic.Int64
	pendingCheckpoints map[string]string // guarded by dbMu; never a license to delete or archive a source
	evidence *evrStore // optional independent evidence index; immutable after open
	evidenceRecovery EVRRecoveryReport
	autoFault bool
	autoFaultErr atomic.Pointer[error]
	writeBatches,writeNS,maxWriteNS,rotationCount,rotationNS,maxRotationNS atomic.Int64
	pipelineWaitNS,pipelineGroups atomic.Int64
	archiveCancel context.CancelFunc
	archiveDone chan struct{}
	archiveErr atomic.Pointer[error]
	writeErr     atomic.Pointer[error] // most recent failed batch; available during recording
 	captureGaps captureGapCounters
	captureSlots chan struct{}         // bounds queued network buffers independently of small decoded packets
	Dropped      atomic.Int64          // 拒收或写盘失败记录数，状态栏会提示
	Accepted     atomic.Int64          // 成功入队数
	RejectedFull atomic.Int64          // 队列已满拒收数
	RejectedSpace atomic.Int64 // explicitly suppressed low-priority network observations
	captureSpace *captureSpaceMonitor
	RejectedClosed atomic.Int64        // 关闭后拒收数
	RejectedWriteFailed atomic.Int64   // 写入故障后拒收数
	Committed    atomic.Int64          // 已提交记录数
	Uncommitted  atomic.Int64          // 关闭时确认未提交记录数
	OutcomeUnknown atomic.Int64        // 提交结果不确定记录数
	running      sync.Map              // 本进程里开始了、还没结束的会话 ID
	sent         txFrames              // 最近的请求帧，异常行写入 anomalies 时配对
}

// DefaultPath 返回本机数据库位置：macOS 为 ~/Library/Application Support/ModbusAIStudio/records-v1.6.0/packets.sqlite3，
// Windows 为 %AppData%\ModbusAIStudio\records-v1.6.0\packets.sqlite3。写满后使用同目录下的编号文件。
// 此前版本的报文库（如 1.5.0 及以前的 packets.db 或旧根目录文件）保留不删，见 legacyExt。
func DefaultPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	dir = filepath.Join(dir, "ModbusAIStudio", ProductionRecordDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return filepath.Join(dir, "packets.sqlite3"), nil
}

// Open 打开（不存在时创建）数据库。WAL 模式，多个进程可以同时写。
func Open(path string) (*Recorder, error) { return open(path, false, recorderQueueLimit) }

// OpenDaily 在 dir 下按天记录：packets-YYYYMMDD-001.sqlite3，单个文件写满 50 MB 换下一个编号，
// 过了零点换新日期的文件。表结构与 Open 相同，桌面版历史报文用“打开文件…”按路径只读查看这些文件。
func OpenDaily(dir string) (*Recorder, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	return open(filepath.Join(dir, "packets.sqlite3"), true, recorderQueueLimit)
}

// Keep bounded ingress headroom for measured EVR index/commit stalls.
// At 10,500 records/s, 32,768 packet slots cover about 3.1 seconds; the
// independent raw-capture queue covers about 1.56 seconds. Neither queue
// retries or silently discards records: a full queue remains an explicit error.
const recorderQueueLimit = 32768
const recorderCaptureQueueLimit = 16384

func open(path string, daily bool, buffer int) (*Recorder, error) {
	r := &Recorder{root: path, path: path, daily: daily, sessions: make(map[int64]sessionRecord), ch: make(chan item, buffer), captureSlots: make(chan struct{}, min(buffer, recorderCaptureQueueLimit)), done: make(chan struct{})}
	files, err := r.Files()
	if err != nil {
		return nil, err
	}
	if len(files) > 0 {
		r.path = files[len(files)-1]
	}
	if daily && (len(files) == 0 || r.fileDay(r.path) != today()) {
		if r.path, err = r.reserveFile(); err != nil {
			return nil, fmt.Errorf("创建报文数据库失败：%w", err)
		}
	}
	r.db, err = openDatabase(r.path)
	if errors.Is(err, errSizeLimit) || isFull(err) {
		// Schema upgrades may need more pages than the archive has left.
		// Preserve its rows and initialize a successor under the same limit.
		if r.path, err = r.reserveFile(); err == nil {
			r.db, err = openDatabase(r.path)
		}
	}
	if err != nil {
		if r.db != nil {
			_ = r.db.Close()
		}
		return nil, fmt.Errorf("打开报文数据库 %s 失败：%w", path, err)
	}
	r.readDB, err = openReadPool(r.path, daily)
	if err != nil {
		_ = r.db.Close()
		return nil, fmt.Errorf("打开报文只读连接池 %s 失败：%w", r.path, err)
	}
	if err := r.publishVolume(r.path, ""); err != nil {
		_ = r.readDB.Close()
		_ = r.db.Close()
		return nil, fmt.Errorf("publish recorder volume: %w", err)
	}
	if os.Getenv("MODBUS_LIVE_EVR")=="1" {
		r.evidence,err=openEVRStore(path)
		if err==nil { err=r.evidence.locked(context.Background(),func(c *sql.Conn)error{return requireEvidenceOpen(context.Background(),c)}) }
		if err==nil { r.evidenceRecovery,err=r.evidence.recover(context.Background()) }
		if err!=nil { if r.evidence!=nil { r.evidence.db.Close() };r.readDB.Close();r.db.Close();return nil,fmt.Errorf("EVR startup recovery: %w",err) }
	}
	r.autoFault=os.Getenv("MODBUS_ERROR_AUTO")=="1"
	if r.autoFault&&r.evidence==nil { r.readDB.Close();r.db.Close();return nil,errors.New("MODBUS_ERROR_AUTO requires MODBUS_LIVE_EVR=1") }
	if err:=r.startCaptureSpaceMonitor();err!=nil {if r.evidence!=nil{r.evidence.db.Close()};r.readDB.Close();r.db.Close();return nil,err}
	if r.evidence!=nil { r.evidence.startCheckpointWorker(func()bool{return len(r.ch)>max(1,min(cap(r.ch),recorderCaptureQueueLimit)/8)}) }
	go r.loop()
	if os.Getenv("MODBUS_AUTO_SNAPSHOT") == "1" { r.startSnapshotMaintenance() }
	return r, nil
}

var errSizeLimit = errors.New("报文数据库超过 50 MB 页数上限")

func openDatabase(path string) (*sql.DB, error) {
	db, err := sql.Open(driverName, writeDSN(path))
	if err != nil {
		return nil, err
	}
	// The writer is deliberately single-connection. Verify its connection-local
	// pragmas before schema changes or accepting records.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	pingCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	err = db.PingContext(pingCtx)
	cancel()
	if err == nil {
		var journal string
		err = db.QueryRow("PRAGMA journal_mode").Scan(&journal)
		if err == nil && journal != "wal" {
			err = fmt.Errorf("SQLite writer requires WAL mode, got %q", journal)
		}
	}
	if err == nil {
		var foreignKeys, busyTimeout int
		if err = db.QueryRow("PRAGMA foreign_keys").Scan(&foreignKeys); err == nil {
			err = db.QueryRow("PRAGMA busy_timeout").Scan(&busyTimeout)
		}
		if err == nil && (foreignKeys != 1 || busyTimeout < 5000) {
			err = fmt.Errorf("SQLite writer pragmas not applied: foreign_keys=%d busy_timeout=%d", foreignKeys, busyTimeout)
		}
	}
	var size, pages, allowed, actual int64
	if err == nil {
		err = db.QueryRow("PRAGMA page_size").Scan(&size)
	}
	if err == nil {
		err = db.QueryRow("PRAGMA page_count").Scan(&pages)
	}
	if err == nil {
		allowed = MaxFileBytes / size
		if pages > allowed {
			err = errSizeLimit
		} else {
			// Set the cap before CREATE INDEX or migrations can grow an old file.
			err = db.QueryRow(fmt.Sprintf("PRAGMA max_page_count = %d", allowed)).Scan(&actual)
			if err == nil && actual > allowed {
				// SQLite cannot lower the cap below the current page count. A
				// concurrent connection may have grown the file since our check.
				err = errSizeLimit
			}
		}
	}
	if err == nil {
		_, err = db.Exec(schema)
	}
	if err == nil {
		err = migrate(db)
	}
	if err == nil {
		_, err = db.Exec("PRAGMA journal_size_limit = 0")
	}
	if err != nil {
		if db != nil {
			db.Close()
		}
		return nil, fmt.Errorf("打开报文数据库 %s 失败：%w", path, err)
	}
	return db, nil
}

// migrate 串行升级旧库的日志、连接标识和压缩标记列，失败时整次回滚。
func migrate(db *sql.DB) error {
	ctx := context.Background()
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	// Take SQLite's write lock before checking columns: other instances wait,
	// then see the committed schema instead of racing to add the same column.
	if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return err
	}
	defer conn.ExecContext(ctx, "ROLLBACK")
	query := func(statement string, args ...any) (*sql.Rows, error) {
		return conn.QueryContext(ctx, statement, args...)
	}
	have := make(map[string]map[string]bool)
	for _, c := range []struct{ table, name, def string }{
		{"anomalies", "is_control", "INTEGER NOT NULL DEFAULT 0"},
		{"events", "window", "INTEGER NOT NULL DEFAULT 0"},
		{"events", "analysis", "TEXT NOT NULL DEFAULT ''"},
		{"events", "tx", "BLOB"}, {"events", "rx", "BLOB"},
		{"events", "data_codec", "INTEGER NOT NULL DEFAULT 0"},
		{"packets", "connection_id", "TEXT NOT NULL DEFAULT ''"},
		{"packets", "raw_codec", "INTEGER NOT NULL DEFAULT 0"},
	} {
		if have[c.table] == nil {
			columns, err := queryColumns(query, c.table)
			if err != nil {
				return err
			}
			have[c.table] = columns
		}
		if !have[c.table][c.name] {
			if _, err := conn.ExecContext(ctx, `ALTER TABLE `+c.table+` ADD COLUMN `+c.name+` `+c.def); err != nil {
				return err
			}
			have[c.table][c.name] = true
		}
	}
	if err := migrateIdentity(ctx, conn); err != nil {
		return err
	}
	if err := migrateAI(ctx, conn); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, liveProjectionSchema); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, "INSERT OR IGNORE INTO live_volume_identity(singleton,id) VALUES(1,?)",rand.Text()); err != nil { return err }
	if err := migrateLiveCursor(ctx, conn); err != nil { return err }
	_, err = conn.ExecContext(ctx, "COMMIT")
	return err
}

func databaseColumns(db *sql.DB, table string) (map[string]bool, error) {
	return queryColumns(db.Query, table)
}

func queryColumns(query func(string, ...any) (*sql.Rows, error), table string) (map[string]bool, error) {
	rows, err := query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	have := map[string]bool{}
	for rows.Next() {
		var cid, notnull, pk int
		var name, typ string
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err != nil {
			return nil, err
		}
		have[name] = true
	}
	return have, rows.Err()
}

// Record queues a decoded protocol packet. It returns ErrQueueFull when the bounded queue cannot accept it.
func (r *Recorder) Record(session int64, p modbus.Packet) error {
	p.Raw = bytes.Clone(p.Raw)
	it:=item{session:session,p:p}
	if r.evidence!=nil&&len(p.Raw)>0 { it.evidenceUID=newDecodedEvidenceUID();if it.p.Time.IsZero(){it.p.Time=time.Now()} }
	return r.enqueue(it)
}

func (r *Recorder) enqueue(it item) error {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.closed.Load() {
		r.RejectedClosed.Add(1)
		r.Dropped.Add(1)
		return ErrClosed
	}
	if r.writeErr.Load() != nil {
		if it.capture != nil { r.captureGaps.noteSession(it.session,"WRITE_FAILED") }
		r.RejectedWriteFailed.Add(1)
		r.Dropped.Add(1)
		return ErrWriteFailed
	}
	select {
	case r.ch <- it:
		r.Accepted.Add(1)
		return nil
	default:
		if it.capture != nil { r.captureGaps.noteSession(it.session,"QUEUE_FULL") }
		r.RejectedFull.Add(1)
		r.Dropped.Add(1)
		return ErrQueueFull
	}
}

// LastWriteError reports the most recent failed batch, including affected sessions and times.
func (r *Recorder) LastWriteError() error {
	if err := r.writeErr.Load(); err != nil {
		return *err
	}
	return nil
}

// queuedItemBytes estimates payload bytes before compression. Keep one SQLite
// transaction comfortably below the 50 MB volume limit even with large frames.
func queuedItemBytes(it item) int {
	if it.capture != nil {
		p := it.capture.record
		return len(p.Raw) + len(p.Detail) + len(p.Layer) + len(p.Direction) + len(it.capture.connection) + 64
	}
	if it.controlResult != nil {
		v := it.controlResult
		return len(v.connection) + len(v.group) + len(v.verdict) + len(v.detail) + 64
	}
	n := len(it.p.Raw) + len(it.p.ControlGroup) + 128
	if it.p.Err != nil {
		n += len(it.p.Err.Error())
	}
	return n
}

const maxBatchBytes = 16 << 20

// The synchronous fallback must check the incoming item before append: a
// capture may lower the count limit of an already accumulated decoded group.
func synchronousBatchLimit(evidence,hasCapture bool) int {
	if evidence && !hasCapture { return evrGroupLimit }
	return 500
}

func synchronousBatchNeedsFlush(count, batchBytes, nextBytes, limit int) bool {
	return count > 0 && (count >= limit || nextBytes > maxBatchBytes-batchBytes)
}

func (r *Recorder) loop() {
	defer close(r.done)
	if r.evidence!=nil&&os.Getenv("MODBUS_EVR_PIPELINE")!="0" { r.loopEvidencePipeline();return }
	tick := time.NewTicker(150 * time.Millisecond)
	defer tick.Stop()
	var batch []item
	var batchBytes int
	var batchHasCapture bool
	failed := false
	unknownInBatch := int64(0)
	flush := func() {
		if len(batch) == 0 || failed {
			return
		}
		var err error
		if r.evidence!=nil { err=r.evidence.write(context.Background(),batch);if err==nil{err=r.evidence.writeNetwork(context.Background(),batch)} }
		for attempt := 0; err==nil && attempt < 3; attempt++ {
			err = r.insert(batch)
			if err == nil || !isBusy(err) {
				break
			}
			// A BUSY/LOCKED error before COMMIT is a confirmed rollback; retry
			// with bounded backoff. Commit errors are wrapped separately and
			// are never automatically replayed.
			time.Sleep(time.Duration(25<<attempt) * time.Millisecond)
			if attempt<2 { err=nil }
		}
		if err != nil {
			failure := batchFailure(batch, err)
			r.writeErr.Store(&failure)
			if errors.Is(err, ErrCommitOutcomeUnknown) {
				unknownInBatch = int64(len(batch))
				r.OutcomeUnknown.Add(unknownInBatch)
			}
			failed = true
			return // Keep the failed batch in memory; never replay an uncertain commit.
		}
		r.Committed.Add(int64(len(batch)))
		if r.autoFault { r.queuePacketFaults(batch) }
		clear(batch)
		batch = batch[:0]
		batchBytes = 0
		batchHasCapture = false
	}
	for {
		select {
		case it, ok := <-r.ch:
			if !ok {
				if !failed {
					flush()
				}
				if failed && len(batch) > 0 {
					uncommitted := int64(len(batch)) - unknownInBatch
					if uncommitted > 0 {
						r.Uncommitted.Add(uncommitted)
					}
					r.Dropped.Add(int64(len(batch)))
					for i,it := range batch { if it.capture != nil { if int64(i)<unknownInBatch { r.captureGaps.noteSession(it.session,"COMMIT_UNKNOWN") } else { r.captureGaps.noteSession(it.session,"UNCOMMITTED") } } }
					clear(batch)
				}
				r.flushCaptureGaps()
				// A successful pending retry may leave a second set of counters.
				if r.CaptureGapError()==nil { r.flushCaptureGaps() }
				if r.autoFault&&!failed { r.finishAutoFaults() }
				return
			}
			if it.capture != nil {
				<-r.captureSlots
			}
			if failed {
				r.Uncommitted.Add(1);r.Dropped.Add(1)
				if it.capture!=nil{r.captureGaps.noteSession(it.session,"UNCOMMITTED")}
				continue
			}
			n := queuedItemBytes(it)
			limit := synchronousBatchLimit(r.evidence != nil, batchHasCapture || it.capture != nil)
			if synchronousBatchNeedsFlush(len(batch), batchBytes, n, limit) {
				flush()
				if failed {
					r.Uncommitted.Add(1);r.Dropped.Add(1)
					if it.capture!=nil{r.captureGaps.noteSession(it.session,"UNCOMMITTED")}
					continue
				}
			}
			batchBytes += n
			batch = append(batch, it)
			batchHasCapture = batchHasCapture || it.capture != nil
			limit = synchronousBatchLimit(r.evidence != nil, batchHasCapture)
			if !failed && (len(batch) >= limit || batchBytes >= maxBatchBytes) {
				flush()
			}
		case <-tick.C:
			flush()
			r.flushCaptureGaps()
			if r.autoFault&&!failed&&len(r.ch)==0 { r.finishAutoFaults() }
		}
	}
}

func (r *Recorder) insert(batch []item) error {
	started:=time.Now();defer func(){n:=time.Since(started).Nanoseconds();r.writeBatches.Add(1);r.writeNS.Add(n);atomicMax(&r.maxWriteNS,n)}()
	r.dbMu.Lock()
	defer r.dbMu.Unlock()
	return r.insertLocked(batch)
}

func (r *Recorder) insertLocked(batch []item) error {
	err := r.writeLocked(func() error {
		// Rebuild on every retry: rotation requires each session in the new file.
		seen := make(map[int64]struct{})
		for _, it := range batch {
			if _, ok := seen[it.session]; ok {
				continue
			}
			if err := r.ensureSessionLocked(it.session); err != nil {
				return err
			}
			seen[it.session] = struct{}{}
		}
		return r.insertBatch(batch)
	})
	// Keep the accepted batch atomic. writeLocked already rotates once on
	// SQLITE_FULL; if the whole batch still cannot fit, retain it as uncommitted
	// instead of committing only a prefix and making accounting ambiguous.
	return err
}

func (r *Recorder) insertBatch(batch []item) error {
	tx, err := r.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for offset:=0;offset<len(batch);offset+=evrSegmentLimit{
		if err:=insertCaptures(tx,batch[offset:min(offset+evrSegmentLimit,len(batch))]);err!=nil{return err}
	}
	captureOnly:=len(batch)>0
	for _,it:=range batch{if it.capture==nil{captureOnly=false;break}}
	if captureOnly{
		if err:=tx.Commit();err!=nil{return fmt.Errorf("%w: %v",ErrCommitOutcomeUnknown,err)}
		return nil
	}
	const columns = "session_id,time,request_id,direction,protocol,slave,tx_id,function,address,count,raw,status,rtt_us,error,connection_id,raw_codec"
	const params = "?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?"
	st, err := tx.Prepare("INSERT INTO packets (" + columns + ") VALUES (" + params + ")")
	if err != nil {
		return err
	}
	defer st.Close()
	controls, err := tx.Prepare("INSERT INTO control_packets (" + columns + ",control_group) VALUES (" + params + ",?)")
	if err != nil {
		return err
	}
	defer controls.Close()
	projection, err := prepareLiveProjection(tx)
	if err != nil { return err }
	defer projection.close()
	// 异常行同时写进 anomalies，和 packets 在同一个事务里，不会只写了一边
	ast, err := tx.Prepare(`INSERT INTO anomalies (session_id, time, request_id, connection_id, direction, protocol, slave, tx_id,
		function, address, count, status, error, rtt_us, tx_time, tx_raw, rx_raw,is_control) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?,?)`)
	if err != nil {
		return err
	}
	defer ast.Close()
	for _, it := range batch {
		if it.capture != nil {
			continue
		}
		if it.controlResult != nil {
			if err := it.controlResult.insert(tx, it.session); err != nil {
				return err
			}
			continue
		}
		p := it.p
		raw, codec, err := encodePacket(p)
		if err != nil {
			return err
		}
		var e any
		if p.Err != nil {
			e = p.Err.Error()
		}
		args := []any{it.session, p.Time.UnixMicro(), p.RequestID, string(p.Dir), string(p.Mode), p.Slave, p.TxID,
			byte(p.Function), p.Address, p.Count, raw, string(p.Status), p.RTT.Microseconds(), e, p.ConnectionID, codec}
		stmt := st
		if p.IsControl() {
			stmt = controls
			args = append(args, p.ControlGroup)
		}
		res, err := stmt.Exec(args...)
		if err != nil { return err }
		legacyID, err := res.LastInsertId()
		if err != nil { return err }
		if err := projection.packet(it.session, legacyID, p); err != nil { return err }
		key := txKey{it.session, p.ConnectionID, p.RequestID}
		if err := r.recordControl(tx, it.session, p, key); err != nil {
			return err
		}
		if p.Dir == modbus.DirTX && p.Status == modbus.StatusSent {
			r.sent.put(key, sentFrame{p.Time.UnixMicro(), p.Raw})
		}
		if !abnormal(p.Status) {
			continue
		}
		var txTime, txRaw, rxRaw any
		if p.Dir == modbus.DirTX { // 发送失败：这一行本身就是请求帧
			txTime, txRaw = p.Time.UnixMicro(), p.Raw
		} else {
			rxRaw = p.Raw
			if f, ok := r.sent.get(key); ok && p.Status != modbus.StatusLate { // 晚到帧不一定属于这条请求，不配对
				txTime, txRaw = f.time, f.raw
			}
		}
		if _, err := ast.Exec(it.session, p.Time.UnixMicro(), p.RequestID, p.ConnectionID, string(p.Dir), string(p.Mode), p.Slave, p.TxID,
			byte(p.Function), p.Address, p.Count, string(p.Status), e, p.RTT.Microseconds(), txTime, txRaw, rxRaw, p.IsControl()); err != nil {
			return err
		}
	}
	if err := projection.flush(); err != nil { return err }
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("%w: %v", ErrCommitOutcomeUnknown, err)
	}
	return nil
}

// Anomaly 是 anomalies 表的一行：一条异常收发和同一请求发出的请求帧。
type Anomaly struct {
	Packet modbus.Packet // 异常的那一行（超时、异常、非标准响应、不匹配、晚到、校验错误、连接错误……）
	TXTime time.Time     // 请求发送时间；没有配对到请求帧时为零值
	TX     []byte        // 请求帧；晚到帧或没有记录到时为空
}

// Anomalies 返回会话最后 limit 条异常记录，按时间正序。1.4.0 之前的文件没有这张表，返回空。
func (r *Recorder) Anomalies(session int64, limit int) ([]Anomaly, error) {
	r.readMu.RLock()
	defer r.readMu.RUnlock()
	db := r.queryDB()
	var name string
	switch err := db.QueryRow(`SELECT name FROM sqlite_master WHERE type = 'table' AND name = 'anomalies'`).Scan(&name); {
	case errors.Is(err, sql.ErrNoRows):
		return nil, nil
	case err != nil:
		return nil, err
	}
	cols, err := databaseColumns(db, "anomalies")
	if err != nil {
		return nil, err
	}
	flag := "0"
	if cols["is_control"] {
		flag = "is_control"
	}
	rows, err := db.Query(`SELECT time, request_id, connection_id, direction, protocol, slave, tx_id, function, address, count,
		status, error, rtt_us, tx_time, tx_raw, rx_raw, `+flag+` FROM anomalies WHERE session_id = ? ORDER BY id DESC LIMIT ?`, session, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Anomaly
	for rows.Next() {
		var a Anomaly
		p := &a.Packet
		var t, rtt int64
		var txTime sql.NullInt64
		var fn byte
		var e sql.NullString
		if err := rows.Scan(&t, &p.RequestID, &p.ConnectionID, &p.Dir, &p.Mode, &p.Slave, &p.TxID, &fn, &p.Address, &p.Count,
			&p.Status, &e, &rtt, &txTime, &a.TX, &p.Raw, &p.ControlCommand); err != nil {
			return nil, err
		}
		p.Function = modbus.FunctionCode(fn)
		p.Time, p.RTT = time.UnixMicro(t), time.Duration(rtt)*time.Microsecond
		if e.Valid {
			p.Err = errors.New(e.String)
		}
		if txTime.Valid {
			a.TXTime = time.UnixMicro(txTime.Int64)
		}
		out = append(out, a)
	}
	slices.Reverse(out)
	return out, rows.Err()
}

// queryDB returns the active read-only pool. Temporary archive readers fall back
// to db because their Recorder value is constructed around one read-only handle.
func (r *Recorder) queryDB() *sql.DB {
	if r.readDB != nil {
		return r.readDB
	}
	return r.db
}

// Close drains accepted records, then closes readers before the writer so WAL
// checkpoints are not held open by this process's read pool.
func (r *Recorder) Close() error {
	r.closeOnce.Do(func() {
		r.mu.Lock()
		r.closed.Store(true)
		close(r.ch)
		r.mu.Unlock()
		<-r.done
		if r.captureSpace!=nil{r.captureSpace.cancel();<-r.captureSpace.done}
		if r.archiveCancel != nil { r.archiveCancel(); <-r.archiveDone }
		r.dbMu.Lock()
		defer r.dbMu.Unlock()
		r.readMu.Lock()
		defer r.readMu.Unlock()
		r.collectRotationCleanup(true)
		var readErr error
		if r.readDB != nil {
			readErr = r.readDB.Close()
		}
		var evidenceErr error
		if r.evidence!=nil { evidenceErr=errors.Join(r.evidence.stopCheckpointWorker(),r.evidence.db.Close()) }
		r.closeErr = errors.Join(r.LastWriteError(), r.rotationCleanupErr, r.CaptureGapError(), r.AutoFaultError(), readErr, evidenceErr, r.db.Close())
	})
	return r.closeErr
}

// Check synchronous writes after taking dbMu. Queued packets deliberately do
// not use this guard: Close must flush them after marking the recorder closed.
func (r *Recorder) checkOpen() error {
	if r.closed.Load() {
		return ErrClosed
	}
	return nil
}

// StartSession 在连接建立时调用，返回会话 ID。
func (r *Recorder) StartSession(mode modbus.Mode, target string, window int) (int64, error) {
	r.dbMu.Lock()
	defer r.dbMu.Unlock()
	if err := r.checkOpen(); err != nil {
		return 0, err
	}
	id, err := nextSessionID()
	if err != nil {
		return 0, err
	}
	s := sessionRecord{start: time.Now().UnixMilli(), protocol: string(mode), target: target, window: window}
	err = r.writeLocked(func() error { return s.insert(r.db, id) })
	if err != nil {
		return 0, err
	}
	if err == nil {
		r.sessions[id] = s
		r.running.Store(id, true)
	}
	return id, err
}

// EndSession 在断开时调用。
func (r *Recorder) EndSession(id int64) error {
	r.dbMu.Lock()
	defer r.dbMu.Unlock()
	if err := r.checkOpen(); err != nil {
		return err
	}
	r.running.Delete(id)
	end := time.Now().UnixMilli()
	err := r.writeLocked(func() error {
		if err := r.ensureSessionLocked(id); err != nil {
			return err
		}
		_, err := r.db.Exec(`UPDATE sessions SET ended_at = ? WHERE id = ?`, end, id)
		return err
	})
	if err == nil {
		s := r.sessions[id]
		s.end = sql.NullInt64{Int64: end, Valid: true}
		r.sessions[id] = s
	}
	return err
}

// Running 表示会话是本进程里正在进行的连接。没有结束时间、又不在进行中的会话，是程序异常退出留下的。
func (r *Recorder) Running(id int64) bool {
	_, ok := r.running.Load(id)
	return ok
}

// 日志的种类。
const (
	EventConnectFail = "CONNECT_FAIL" // 连接或重连失败
	EventReadFail    = "READ_FAIL"    // 读取窗口开始出错（同一种错误连续出现只记第一次）
	EventReadOK      = "READ_OK"      // 读取窗口恢复正常
	EventDisconnect  = "DISCONNECT"   // 连接中途断开
	EventReconnect   = "RECONNECT"    // 重连成功
	EventConnect     = "CONNECT"      // 连接建立，TCP 记两端地址
)

// Event 是一条日志：连接失败、读取失败与恢复、断开、重连，带原因分析和出错时抓到的原始报文。
type Event struct {
	Time     time.Time
	Kind     string
	Window   int    // 读取窗口编号，与连接有关的为 0
	Detail   string // 一行结论
	Analysis string // 原因分析和原始报文的逐字段解析
	TX, RX   []byte // 出错请求和收到的响应，没有时为空
}

// Log 写一条日志。写得很少（同一种错误连续出现只记一次），直接同步写入。Time 为零值时取当前时间。
func (r *Recorder) Log(session int64, e Event) error {
	stored, err := storeEvent(e)
	if err != nil {
		return err
	}
	r.dbMu.Lock()
	defer r.dbMu.Unlock()
	if err := r.checkOpen(); err != nil {
		return err
	}
	if e.Time.IsZero() {
		e.Time = time.Now()
	}
	err = r.writeLocked(func() error {
		if err := r.ensureSessionLocked(session); err != nil {
			return err
		}
		tx, err := r.db.Begin()
		if err != nil { return err }
		defer tx.Rollback()
		res, err := tx.Exec(`INSERT INTO events (session_id, time, kind, detail, window, analysis, tx, rx, data_codec) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			session, e.Time.UnixMilli(), e.Kind, stored.text(stored.detail, eventDetail), e.Window, stored.text(stored.analysis, eventAnalysis), stored.tx, stored.rx, stored.codec)
		if err != nil { return err }
		id, err := res.LastInsertId()
		if err != nil { return err }
		if err := projectLog(tx, session, id, e); err != nil { return err }
		if err := tx.Commit(); err != nil { return fmt.Errorf("%w: %v", ErrCommitOutcomeUnknown, err) }
		return nil
	})
	if err==nil&&r.autoFault&&(e.Kind==EventConnectFail||e.Kind==EventReadFail||e.Kind==EventDisconnect){r.scheduleAutoFault(session,e.Time)}
	return err
}

// Events 按时间正序返回会话的日志。
func (r *Recorder) Events(session int64) ([]Event, error) {
	r.readMu.RLock()
	defer r.readMu.RUnlock()
	db := r.queryDB()
	columns, err := databaseColumns(db, "events")
	if err != nil {
		return nil, err
	}
	codecColumn := "0"
	if columns["data_codec"] {
		codecColumn = "data_codec"
	}
	rows, err := db.Query(`SELECT time, kind, detail, window, analysis, tx, rx, `+codecColumn+` FROM events WHERE session_id = ? ORDER BY id`, session)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		var e Event
		var t int64
		var stored storedEvent
		var detail, analysis []byte
		if err := rows.Scan(&t, &e.Kind, &detail, &e.Window, &analysis, &stored.tx, &stored.rx, &stored.codec); err != nil {
			return nil, err
		}
		stored.detail, stored.analysis = detail, analysis
		if err := restoreEvent(&e, stored); err != nil {
			return nil, fmt.Errorf("读取会话 %d 的日志：%w", session, err)
		}
		e.Time = time.UnixMilli(t)
		out = append(out, e)
	}
	return out, rows.Err()
}

// Session 是一次连接的概况。
type Session struct {
	ID          int64
	Start, End  time.Time // End 为零值表示进行中或没有正常断开
	Mode        modbus.Mode
	Target      string
	Window      int
	Packets     int
	Errors      int // 状态不是 SENT / SUCCESS 的记录数
	Disconnects int // 连接中途断开的次数
	Faults      int // 连接失败、读取出错的次数（同一种错误连续出现算一次）
}

// Sessions 按时间倒序返回最近的会话。
func (r *Recorder) Sessions(limit int) ([]Session, error) {
	r.readMu.RLock()
	defer r.readMu.RUnlock()
	db := r.queryDB()
	// LIMIT first keeps summary work proportional to the selected sessions,
	// instead of scanning every archived packet before selecting recent ones.
	var hasControls bool
	if err := db.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='control_packets')").Scan(&hasControls); err != nil {
		return nil, err
	}
	counts := "(SELECT count(*) FROM packets p WHERE p.session_id=s.id)"
	failures := "(SELECT count(*) FROM packets p WHERE p.session_id=s.id AND p.status NOT IN ('SENT','SUCCESS'))"
	if hasControls {
		counts += " + (SELECT count(*) FROM control_packets p WHERE p.session_id=s.id)"
		failures += " + (SELECT count(*) FROM control_packets p WHERE p.session_id=s.id AND p.status NOT IN ('SENT','SUCCESS'))"
	}
	rows, err := db.Query(`WITH recent AS (
		SELECT id, started_at, ended_at, protocol, target, window FROM sessions
		ORDER BY started_at DESC, id DESC LIMIT ?
	)
		SELECT s.id, s.started_at, s.ended_at, s.protocol, s.target, s.window,
		`+counts+`, `+failures+`,
		(SELECT COUNT(*) FROM events e WHERE e.session_id = s.id AND e.kind = 'DISCONNECT'),
		(SELECT COUNT(*) FROM events e WHERE e.session_id = s.id AND e.kind IN ('CONNECT_FAIL', 'READ_FAIL'))
		FROM recent s ORDER BY s.started_at DESC, s.id DESC`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Session
	for rows.Next() {
		var s Session
		var start int64
		var end sql.NullInt64
		if err := rows.Scan(&s.ID, &start, &end, &s.Mode, &s.Target, &s.Window, &s.Packets, &s.Errors, &s.Disconnects, &s.Faults); err != nil {
			return nil, err
		}
		s.Start = time.UnixMilli(start)
		if end.Valid {
			s.End = time.UnixMilli(end.Int64)
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// Packets 返回会话最后 limit 条收发记录，按时间正序。
func (r *Recorder) Packets(session int64, limit int) ([]modbus.Packet, error) {
	return r.packets(session, limit, nil)
}
func (r *Recorder) packets(session int64, limit int, control *bool) ([]modbus.Packet, error) {
	r.readMu.RLock()
	defer r.readMu.RUnlock()
	db := r.queryDB()
	columns, err := databaseColumns(db, "packets")
	if err != nil {
		return nil, err
	}
	connectionColumn := "''"
	if columns["connection_id"] {
		connectionColumn = "connection_id"
	}
	codecColumn := "0"
	if columns["raw_codec"] {
		codecColumn = "raw_codec"
	}
	source, err := packetSource(db)
	if err != nil {
		return nil, err
	}
	predicate := ""
	if control != nil {
		// Historical files have no workflow tag. Known write functions can still be identified.
		predicate = " AND (is_control OR function IN (5,6,15,16,21,22,23))"
		if !*control {
			predicate = " AND NOT (is_control OR function IN (5,6,15,16,21,22,23))"
		}
	}
	rows, err := db.Query(`SELECT time, request_id, direction, protocol, slave, tx_id, function, address, count, raw,
		status, rtt_us, error, `+connectionColumn+`, `+codecColumn+`,is_control FROM `+source+` WHERE session_id = ? `+predicate+` ORDER BY time DESC,id DESC,is_control DESC LIMIT ?`, session, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []modbus.Packet
	for rows.Next() {
		var p modbus.Packet
		var t, rtt int64
		var fn byte
		var codec int
		var e sql.NullString
		if err := rows.Scan(&t, &p.RequestID, &p.Dir, &p.Mode, &p.Slave, &p.TxID, &fn, &p.Address, &p.Count, &p.Raw,
			&p.Status, &rtt, &e, &p.ConnectionID, &codec, &p.ControlCommand); err != nil {
			return nil, err
		}
		p.Function = modbus.FunctionCode(fn)
		if p.Raw, err = decodePacket(p, codec); err != nil {
			return nil, fmt.Errorf("读取会话 %d 的报文：%w", session, err)
		}
		p.Time, p.RTT = time.UnixMicro(t), time.Duration(rtt)*time.Microsecond
		if e.Valid {
			p.Err = errors.New(e.String)
		}
		out = append(out, p)
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, rows.Err()
}

// Prune 删除 before 之前的收发记录，以及已经没有记录、也早于 before 的会话。
func (r *Recorder) Prune(before time.Time) error {
	r.dbMu.Lock()
	defer r.dbMu.Unlock()
	if err := r.checkOpen(); err != nil {
		return err
	}
	tx, err := r.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM ai_runs WHERE finished_at < ?
		OR (finished_at IS NULL AND started_at < ? AND started_at < ?)`, before.UnixMilli(), before.UnixMilli(), time.Now().Add(-24*time.Hour).UnixMilli()); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM control_exchanges WHERE updated_at < ?`, before.UnixMicro()); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM control_packets WHERE time < ?`, before.UnixMicro()); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM packets WHERE time < ?`, before.UnixMicro()); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM events WHERE time < ?`, before.UnixMilli()); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM anomalies WHERE time < ?`, before.UnixMicro()); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM capture_blocks WHERE last_ns < ?`, before.UnixNano()); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM sessions WHERE COALESCE(ended_at, started_at) < ?
		AND NOT EXISTS (SELECT 1 FROM packets WHERE session_id = sessions.id)
		AND NOT EXISTS (SELECT 1 FROM control_packets WHERE session_id=sessions.id)
		AND NOT EXISTS (SELECT 1 FROM events WHERE session_id = sessions.id)
		AND NOT EXISTS (SELECT 1 FROM anomalies WHERE session_id = sessions.id)
		AND NOT EXISTS (SELECT 1 FROM control_exchanges WHERE session_id = sessions.id)
		AND NOT EXISTS (SELECT 1 FROM ai_runs WHERE session_id = sessions.id)
		AND NOT EXISTS (SELECT 1 FROM capture_blocks WHERE session_id = sessions.id)`, before.UnixMilli()); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	for id := range r.sessions {
		if _, active := r.running.Load(id); active {
			continue
		}
		var exists int
		if err := r.db.QueryRow(`SELECT 1 FROM sessions WHERE id = ?`, id).Scan(&exists); errors.Is(err, sql.ErrNoRows) {
			delete(r.sessions, id)
		}
	}
	return nil
}

// EvidenceRecovery reports startup reconciliation results for optional EVR.
func (r *Recorder) EvidenceRecovery() EVRRecoveryReport { return r.evidenceRecovery }

func atomicMax(target *atomic.Int64,n int64){for old:=target.Load();n>old;old=target.Load(){if target.CompareAndSwap(old,n){return}}}
