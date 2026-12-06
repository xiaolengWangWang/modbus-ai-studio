package recorder

import (
	"bytes"
	"database/sql"
	"encoding/binary"
	"fmt"
	"time"

	"modbus-ai-studio/internal/transport"
)

type queuedCapture struct {
	connection string
	record     transport.CaptureRecord
}

// Capture enqueues exactly one transport observation. The caller may reuse Raw after return.
// The returned error means the observation was not accepted; a successful return means it is queued.
func (r *Recorder) Capture(session int64, connection string, p transport.CaptureRecord) error {
	if p.Layer=="NETWORK"&&r.captureSpace!=nil { if err:=r.checkLowPriorityCapture(session);err!=nil{return err} }
	select {
	case r.captureSlots <- struct{}{}:
	default:
		r.mu.RLock()
		defer r.mu.RUnlock()
		if r.closed.Load() { r.RejectedClosed.Add(1); r.Dropped.Add(1); return ErrClosed }
		if r.writeErr.Load()!=nil {r.captureGaps.noteSession(session,"WRITE_FAILED");r.RejectedWriteFailed.Add(1);r.Dropped.Add(1);return ErrWriteFailed}
		r.captureGaps.noteSession(session,"QUEUE_FULL")
		r.RejectedFull.Add(1)
		r.Dropped.Add(1)
		return ErrQueueFull
	}
	p.Raw = bytes.Clone(p.Raw)
	if p.Time.IsZero() {
		p.Time = time.Now()
	}
	it:=item{session:session,capture:&queuedCapture{connection,p}}
	if r.evidence!=nil&&p.Layer=="NETWORK"{it.evidenceUID=newEvidenceUID()}
	if err := r.enqueue(it); err != nil {
		<-r.captureSlots
		return err
	}
	return nil
}

type captureKey struct {
	session    int64
	connection string
}

// Version 1 is a sequence of length-delimited records. Each time is a signed varint
// nanosecond delta from the previous record (first record relative to first_ns).
// Layer, direction and detail use uvarint lengths, followed by their bytes. Link type
// and wire length are uvarints. Raw uses length+1 so a nil observation is distinct
// from a present, empty slice. Blocks are compressed together when that saves space.
type captureBlock struct {
	records     []transport.CaptureRecord
	first, last int64
}

func encodeCaptureBlock(records []transport.CaptureRecord, first int64) []byte {
	data := []byte{1}
	previous := first
	for _, p := range records {
		ns := p.Time.UnixNano()
		data = binary.AppendVarint(data, ns-previous)
		previous = ns
		for _, s := range []string{p.Layer, p.Direction, p.Detail} {
			data = binary.AppendUvarint(data, uint64(len(s)))
			data = append(data, s...)
		}
		data = binary.AppendUvarint(data, uint64(p.LinkType))
		data = binary.AppendUvarint(data, uint64(p.OriginalLength))
		if p.Raw == nil {
			data = append(data, 0)
		} else {
			data = binary.AppendUvarint(data, uint64(len(p.Raw))+1)
			data = append(data, p.Raw...)
		}
	}
	return data
}

func decodeCaptureBlock(data []byte, first int64, count int, visit func(transport.CaptureRecord) error) error {
	if len(data) == 0 || data[0] != 1 {
		return fmt.Errorf("未知抓包块版本")
	}
	data = data[1:]
	next := func() (uint64, bool) {
		n, used := binary.Uvarint(data)
		if used <= 0 {
			return 0, false
		}
		data = data[used:]
		return n, true
	}
	invalid := fmt.Errorf("抓包块数据损坏")
	for range count {
		delta, used := binary.Varint(data)
		if used <= 0 {
			return invalid
		}
		data = data[used:]
		first += delta
		p := transport.CaptureRecord{Time: time.Unix(0, first)}
		for _, field := range []*string{&p.Layer, &p.Direction, &p.Detail} {
			n, ok := next()
			if !ok || n > uint64(len(data)) {
				return invalid
			}
			*field = string(data[:n])
			data = data[n:]
		}
		link, ok := next()
		if !ok || int(link) < 0 || uint64(int(link)) != link {
			return invalid
		}
		p.LinkType = int(link)
		original, ok := next()
		if !ok || int(original) < 0 || uint64(int(original)) != original {
			return invalid
		}
		p.OriginalLength = int(original)
		raw, ok := next()
		if !ok {
			return invalid
		}
		if raw > 0 {
			n := raw - 1
			if n > uint64(len(data)) {
				return invalid
			}
			p.Raw = data[:n:n]
			data = data[n:]
		}
		if err := visit(p); err != nil {
			return err
		}
	}
	if len(data) != 0 {
		return invalid
	}
	return nil
}

func insertCaptures(tx *sql.Tx, batch []item) error {
	blocks := make(map[captureKey]*captureBlock)
	var keys []captureKey
	for _, it := range batch {
		c := it.capture
		if c == nil {
			continue
		}
		key := captureKey{it.session, c.connection}
		b := blocks[key]
		ns := c.record.Time.UnixNano()
		if b == nil {
			b = &captureBlock{first: ns, last: ns}
			blocks[key] = b
			keys = append(keys, key)
		}
		b.records = append(b.records, c.record)
		b.first = min(b.first, ns)
		b.last = max(b.last, ns)
	}
	for _, k := range keys {
		b := blocks[k]
		raw, codec, err := encodeData(encodeCaptureBlock(b.records, b.first))
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO capture_blocks(session_id,connection_id,first_ns,last_ns,record_count,codec,data)
			VALUES(?,?,?,?,?,?,?)`, k.session, k.connection, b.first, b.last, len(b.records), codec, raw); err != nil {
			return err
		}
	}
	return nil
}

// WalkCapturesFile streams capture blocks in insertion order and records in observed order
// within each connection. Read-only legacy archives without capture_blocks yield zero records.
func (r *Recorder) WalkCapturesFile(path string, session int64, visit func(string, transport.CaptureRecord) error) error {
	db, err := readDatabase(path)
	if err != nil {
		return err
	}
	defer db.Close()
	var exists int
	if err := db.QueryRow("SELECT count(*) FROM sqlite_master WHERE type='table' AND name='capture_blocks'").Scan(&exists); err != nil {
		return err
	}
	if exists == 0 {
		return nil
	}
	rows, err := db.Query(`SELECT id,connection_id,first_ns,record_count,codec,data FROM capture_blocks WHERE session_id=? ORDER BY id`, session)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, first int64
		var connection string
		var count, codec int
		var data []byte
		if err := rows.Scan(&id, &connection, &first, &count, &codec, &data); err != nil {
			return err
		}
		payload, err := decodeData(data, codec)
		if err != nil {
			return fmt.Errorf("抓包块 %d: %w", id, err)
		}
		if err := decodeCaptureBlock(payload, first, count, func(p transport.CaptureRecord) error { return visit(connection, p) }); err != nil {
			return fmt.Errorf("抓包块 %d: %w", id, err)
		}
	}
	return rows.Err()
}

func batchFailure(batch []item, err error) error {
	type span struct{ First, Last time.Time }
	ranges := make(map[int64]span)
	for _, it := range batch {
		t := it.p.Time
		if it.capture != nil {
			t = it.capture.record.Time
		}
		if it.controlResult != nil {
			t = it.controlResult.time
		}
		if t.IsZero() {
			t = time.Now()
		}
		s, ok := ranges[it.session]
		if !ok || t.Before(s.First) {
			s.First = t
		}
		if !ok || t.After(s.Last) {
			s.Last = t
		}
		ranges[it.session] = s
	}
	return fmt.Errorf("报文写入失败，会话及时间范围 %v：%w", ranges, err)
}
