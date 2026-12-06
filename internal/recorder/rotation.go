package recorder

import (
	"cmp"
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"modbus-ai-studio/internal/modbus"
)

// MaxFileBytes limits each SQLite database to 50 MB (decimal bytes).
// SQLite's temporary WAL/SHM files are separate from the database file.
const MaxFileBytes int64 = 50_000_000

type sessionRecord struct {
	start            int64
	end              sql.NullInt64
	protocol, target string
	window           int
}

func (s sessionRecord) insert(db *sql.DB, id int64) error {
	_, err := db.Exec(`INSERT OR IGNORE INTO sessions (id, started_at, ended_at, protocol, target, window) VALUES (?, ?, ?, ?, ?, ?)`, id, s.start, s.end, s.protocol, s.target, s.window)
	return err
}

// Random process prefix plus increasing IDs avoids reusing IDs after rotation,
// while preserving creation order for sessions started in the same millisecond.
var sessionIDs struct {
	sync.Mutex
	next int64
}

func nextSessionID() (int64, error) {
	sessionIDs.Lock()
	defer sessionIDs.Unlock()
	if sessionIDs.next == 0 {
		n, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
		if err != nil {
			return 0, err
		}
		sessionIDs.next = n.Int64() + 1
	}
	id := sessionIDs.next
	sessionIDs.next++
	return id, nil
}

// Path is the file currently receiving records, which changes at rotation.
func (r *Recorder) Path() string {
	r.dbMu.RLock()
	defer r.dbMu.RUnlock()
	return r.path
}

// now is the clock for daily file names; tests replace it.
var now = time.Now

func today() string { return now().Format("20060102") }

// dayKey separates the date from the per-day number in daily file indexes.
const dayKey = 1_000_000

// legacyExt 是 1.5.0 及以前桌面版报文库的扩展名。之后新建的文件用 .sqlite3；老用户的 packets.db、
// packets-000001.db 照样列出、接着写，写满后的下一个编号文件用 .sqlite3（不改名搬迁：别的实例可能正开着）。
const legacyExt = ".db"

// fileIndex orders database files. Numbered files (packets-000001.sqlite3) use their
// number; daily files (packets-20261010-001.sqlite3) use date*dayKey + number.
// Outside daily mode the legacy .db names count too, numbered together with the new ones.
// int64 keeps the date key intact on 32-bit ARM.
func (r *Recorder) fileIndex(path string) (int64, bool) {
	ext := filepath.Ext(r.root)
	stem := strings.TrimSuffix(filepath.Base(r.root), ext)
	exts := []string{ext}
	if !r.daily && ext != legacyExt {
		exts = append(exts, legacyExt)
	}
	name := filepath.Base(path)
	for _, e := range exts {
		base, ok := strings.CutSuffix(name, e)
		if !ok {
			continue
		}
		if !r.daily && base == stem {
			return 0, true
		}
		if middle, ok := strings.CutPrefix(base, stem+"-"); ok {
			return r.numberIndex(middle)
		}
	}
	return 0, false
}

// numberIndex parses the part after "packets-": 000001, or 20261010-001 in daily mode.
func (r *Recorder) numberIndex(middle string) (int64, bool) {
	if !r.daily {
		n, err := strconv.ParseInt(middle, 10, 64)
		return n, err == nil && n > 0
	}
	day, num, ok := strings.Cut(middle, "-")
	d, err := strconv.ParseInt(day, 10, 64)
	n, err2 := strconv.ParseInt(num, 10, 64)
	if !ok || len(day) != 8 || err != nil || err2 != nil || n <= 0 || n >= dayKey {
		return 0, false
	}
	return d*dayKey + n, true
}

// fileDay is the YYYYMMDD date of a daily file, or "" for other files.
func (r *Recorder) fileDay(path string) string {
	if k, ok := r.fileIndex(path); ok && r.daily {
		return strconv.FormatInt(k/dayKey, 10)
	}
	return ""
}

// Files lists the original database and its numbered successors, oldest first.
// In daily mode it lists the daily files, oldest day first.
func (r *Recorder) diskFiles() ([]string, error) {
	entries, err := os.ReadDir(filepath.Dir(r.root))
	if err != nil {
		return nil, err
	}
	var files []string
	for _, entry := range entries {
		path := filepath.Join(filepath.Dir(r.root), entry.Name())
		if _, ok := r.fileIndex(path); ok && !entry.IsDir() {
			files = append(files, path)
		}
	}
	slices.SortFunc(files, func(a, b string) int { x, _ := r.fileIndex(a); y, _ := r.fileIndex(b); return cmp.Compare(x, y) })
	return files, nil
}

// reserveFile creates the next empty database file and returns its path:
// packets-000002.sqlite3 after packets-000001.sqlite3 (or a legacy packets-000001.db),
// or in daily mode the next number for today, packets-20261010-002.sqlite3.
func (r *Recorder) reserveFile() (string, error) {
	files, err := r.diskFiles()
	if err != nil {
		return "", err
	}
	day := today()
	var n int64
	for _, f := range files {
		k, _ := r.fileIndex(f)
		switch {
		case !r.daily:
			n = max(n, k)
		case r.fileDay(f) == day:
			n = max(n, k%dayKey)
		}
	}
	ext := filepath.Ext(r.root)
	base := strings.TrimSuffix(r.root, ext)
	for {
		n++
		path := fmt.Sprintf("%s-%06d%s", base, n, ext)
		if r.daily {
			path = fmt.Sprintf("%s-%s-%03d%s", base, day, n, ext)
		}
		// Reserve a unique filename even when several application processes rotate.
		file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		if err := file.Close(); err != nil {
			return "", err
		}
		if err := r.registerCandidate(path); err != nil { return "", err }
		return path, nil
	}
}

func (r *Recorder) rotateLocked() error {
	started:=time.Now();defer func(){n:=time.Since(started).Nanoseconds();r.rotationCount.Add(1);r.rotationNS.Add(n);atomicMax(&r.maxRotationNS,n)}()
	// Bound old-volume cleanup to one in-flight task. A second rotation
	// waits for it rather than accumulating open databases.
	r.collectRotationCleanup(true)
	prepareStart:=time.Now()
	path, err := r.reserveFile()
	if err != nil {
		return err
	}
	next, err := openDatabase(path)
	if err != nil {
		return err
	}
	nextRead, err := openReadPool(path, r.daily)
	if err != nil {
		_ = next.Close()
		return fmt.Errorf("open read pool for rotated volume: %w", err)
	}
	// The caller holds dbMu to serialize writers. readMu independently waits
	// for active queries, allowing WAL readers and the writer to run concurrently.
	r.rotationPrepareNS.Add(time.Since(prepareStart).Nanoseconds())
	swapStart:=time.Now()
	r.readMu.Lock()
	old, oldRead, oldPath := r.db, r.readDB, r.path
	if err := r.publishVolume(path, oldPath); err != nil {
		r.readMu.Unlock()
		_ = nextRead.Close()
		_ = next.Close()
		return fmt.Errorf("publish rotated volume: %w", err)
	}
	r.db, r.readDB, r.path = next, nextRead, path
	r.readMu.Unlock()
	r.rotationPublishNS.Add(time.Since(swapStart).Nanoseconds())
	// No current-pool reader can reference oldRead after the locked swap.
	// Independent file readers can still pin WAL; keep checkpoint_pending.
	if r.done==nil {
		r.applyRotationCleanup(cleanupRotatedVolume(old,oldRead,oldPath))
	}else{
		result:=make(chan rotationCleanupResult,1)
		r.rotationPending=result
		go func(){result<-cleanupRotatedVolume(old,oldRead,oldPath)}()
	}
	return nil
}

func (r *Recorder) writeLocked(write func() error) error {
	if r.daily && r.fileDay(r.path) != today() {
		// Past midnight: continue in a file for the new day. Sessions that
		// span midnight are copied into it by ensureSessionLocked.
		if err := r.rotateLocked(); err != nil {
			return err
		}
	}
	err := write()
	if !isFull(err) {
		return err
	}
	if err := r.rotateLocked(); err != nil {
		return err
	}
	// One retry only: a single row larger than an empty file cannot be stored.
	return write()
}

func (r *Recorder) ensureSessionLocked(id int64) error {
	var exists int
	err := r.db.QueryRow("SELECT 1 FROM sessions WHERE id = ?", id).Scan(&exists)
	if err == nil {
		if _, ok := r.sessions[id]; !ok {
			var s sessionRecord
			if err := r.db.QueryRow("SELECT started_at, ended_at, protocol, target, window FROM sessions WHERE id = ?", id).Scan(&s.start, &s.end, &s.protocol, &s.target, &s.window); err != nil {
				return err
			}
			r.sessions[id] = s
		}
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if s, ok := r.sessions[id]; ok {
		return s.insert(r.db, id)
	}
	files, err := r.Files()
	if err != nil {
		return err
	}
	for i := len(files) - 1; i >= 0; i-- {
		if files[i] == r.path {
			continue
		}
		db, err := readDatabase(files[i])
		if err != nil {
			return err
		}
		var s sessionRecord
		err = db.QueryRow("SELECT started_at, ended_at, protocol, target, window FROM sessions WHERE id = ?", id).Scan(&s.start, &s.end, &s.protocol, &s.target, &s.window)
		db.Close()
		if err == nil {
			r.sessions[id] = s
			return s.insert(r.db, id)
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	return fmt.Errorf("找不到报文会话 %d", id)
}

func openReadPool(path string, web bool) (*sql.DB, error) {
	maxOpen, maxIdle, idleTimeout := 4, 2, 5*time.Minute
	if web {
		maxOpen, maxIdle, idleTimeout = 8, 4, 3*time.Minute
	}
	maxOpen = min(maxOpen, runtime.NumCPU())
	maxIdle = min(maxIdle, maxOpen)
	return openReadDatabase(path, maxOpen, maxIdle, idleTimeout)
}

func openReadDatabase(path string, maxOpen, maxIdle int, idleTimeout time.Duration) (*sql.DB, error) {
	db, err := sql.Open(driverName, readDSN(path))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(maxOpen)
	db.SetMaxIdleConns(maxIdle)
	if idleTimeout > 0 {
		db.SetConnMaxIdleTime(idleTimeout)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	err = db.PingContext(ctx)
	cancel()
	if err == nil {
		var queryOnly int
		err = db.QueryRow("PRAGMA query_only").Scan(&queryOnly)
		if err == nil && queryOnly != 1 {
			err = fmt.Errorf("SQLite reader requires query_only=1, got %d", queryOnly)
		}
	}
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

func readDatabase(path string) (*sql.DB, error) {
	return openReadDatabase(path, 1, 1, 0)
}

// Snapshot copies the database at path, including rows still in its WAL, into a
// new self-contained file dst (which must not exist). It is safe while writing.
func Snapshot(path, dst string) error {
	db, err := sql.Open(driverName, snapshotDSN(path))
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`VACUUM INTO ?`, dst)
	return err
}

// File queries use independent read-only connections, including for the active
// file, so a UI refresh can safely overlap writes and a file rotation.
func (r *Recorder) SessionsFile(path string, limit int) ([]Session, error) {
	db, err := readDatabase(path)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	return (&Recorder{db: db}).Sessions(limit)
}

func (r *Recorder) PacketsFile(path string, session int64, limit int) ([]modbus.Packet, error) {
	db, err := readDatabase(path)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	return (&Recorder{db: db}).Packets(session, limit)
}

// PacketsByClassFile applies the category before LIMIT so polling cannot hide old control exchanges.
func (r *Recorder) PacketsByClassFile(path string, session int64, limit int, control bool) ([]modbus.Packet, error) {
	db, err := readDatabase(path)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	return (&Recorder{db: db}).packets(session, limit, &control)
}

func (r *Recorder) AnomaliesFile(path string, session int64, limit int) ([]Anomaly, error) {
	db, err := readDatabase(path)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	return (&Recorder{db: db}).Anomalies(session, limit)
}

func (r *Recorder) EventsFile(path string, session int64) ([]Event, error) {
	db, err := readDatabase(path)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	return (&Recorder{db: db}).Events(session)
}

type rotationCleanupResult struct{
 path string
 checkpointErr,closeErr error
 elapsed int64
}
func cleanupRotatedVolume(db,read *sql.DB,path string)rotationCleanupResult{
 start:=time.Now()
 result:=rotationCleanupResult{path:path}
 if read!=nil{result.closeErr=read.Close()}
 result.checkpointErr=checkpointVolume(db)
 result.closeErr=errors.Join(result.closeErr,db.Close())
 result.elapsed=time.Since(start).Nanoseconds()
 return result
}
// Caller holds dbMu. Worker never acquires dbMu/readMu and never mutates
// Recorder state; a buffered result lets it finish even when the caller is busy.
func(r *Recorder)collectRotationCleanup(wait bool){
 if r.rotationPending==nil{return}
 if wait{
  start:=time.Now()
  result:=<-r.rotationPending
  r.rotationWaitNS.Add(time.Since(start).Nanoseconds())
  r.rotationPending=nil;r.applyRotationCleanup(result);return
 }
 select{
 case result:=<-r.rotationPending:r.rotationPending=nil;r.applyRotationCleanup(result)
 default:
 }
}
func(r *Recorder)applyRotationCleanup(result rotationCleanupResult){
 r.rotationOldCleanupNS.Add(result.elapsed);atomicMax(&r.maxRotationOldCleanupNS,result.elapsed)
 if result.checkpointErr!=nil{
  if r.pendingCheckpoints==nil{r.pendingCheckpoints=map[string]string{}}
  r.pendingCheckpoints[result.path]=result.checkpointErr.Error()
 }
 if result.closeErr!=nil{r.rotationCleanupErr=errors.Join(r.rotationCleanupErr,fmt.Errorf("old volume cleanup after successful rotation: %w",result.closeErr))}
}
