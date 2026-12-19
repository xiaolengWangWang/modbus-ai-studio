package recorder

import (
	"database/sql"
	"errors"
	"fmt"
	"time"

	"modbus-ai-studio/internal/modbus"
)

const (
	defaultContextRadius = 5
	maxContextRadius     = 50
)

// ContextPacket represents a recorded packet row returned alongside its SQLite
// row ID and session ID for ±N frame context drilldown.
type ContextPacket struct {
	ID        int64
	SessionID int64
	Packet    modbus.Packet
}

func normalizeContextRadius(radius int) int {
	if radius <= 0 {
		return defaultContextRadius
	}
	if radius > maxContextRadius {
		return maxContextRadius
	}
	return radius
}

// ContextAroundPacket returns up to radius packets before and radius packets
// after packetID within the same recording session, ordered chronologically.
func (r *Recorder) ContextAroundPacket(packetID int64, radius int) ([]ContextPacket, error) {
	if r == nil {
		return nil, errors.New("recorder is nil")
	}
	if packetID <= 0 {
		return nil, fmt.Errorf("invalid packet id %d", packetID)
	}
	radius = normalizeContextRadius(radius)

	r.readMu.RLock()
	defer r.readMu.RUnlock()

	db := r.queryDB()
	if db == nil {
		return nil, errors.New("recorder database is closed")
	}
	return r.contextAroundPacketLocked(db, packetID, radius)
}

// ContextAroundRequest locates the recorded packet matching requestID (scoped
// to sessionID when sessionID > 0) and returns its ±radius frame context.
func (r *Recorder) ContextAroundRequest(sessionID int64, requestID uint64, radius int) ([]ContextPacket, error) {
	if r == nil {
		return nil, errors.New("recorder is nil")
	}
	if requestID == 0 {
		return nil, errors.New("invalid request id 0")
	}
	radius = normalizeContextRadius(radius)

	r.readMu.RLock()
	defer r.readMu.RUnlock()

	db := r.queryDB()
	if db == nil {
		return nil, errors.New("recorder database is closed")
	}

	src := packetSource(db)
	var (
		packetID int64
		err      error
	)
	if sessionID > 0 {
		err = db.QueryRow(
			"SELECT id FROM "+src+" WHERE session_id = ? AND request_id = ? ORDER BY is_control ASC, time DESC, id DESC LIMIT 1",
			sessionID, int64(requestID),
		).Scan(&packetID)
	} else {
		err = db.QueryRow(
			"SELECT id FROM "+src+" WHERE request_id = ? ORDER BY is_control ASC, time DESC, id DESC LIMIT 1",
			int64(requestID),
		).Scan(&packetID)
	}
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("request %d not found", requestID)
		}
		return nil, err
	}
	return r.contextAroundPacketLocked(db, packetID, radius)
}

func (r *Recorder) contextAroundPacketLocked(db *sql.DB, packetID int64, radius int) ([]ContextPacket, error) {
	src := packetSource(db)

	var sessionID, anchorTime int64
	err := db.QueryRow(
		"SELECT session_id, time FROM "+src+" WHERE id = ? ORDER BY is_control ASC LIMIT 1",
		packetID,
	).Scan(&sessionID, &anchorTime)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("packet %d not found", packetID)
		}
		return nil, err
	}

	cols := databaseColumns(db, "packets")
	rawCodecExpr := "''"
	if cols["raw_codec"] {
		rawCodecExpr = "COALESCE(raw_codec, '')"
	}
	selectCols := "id, session_id, time, request_id, direction, protocol, slave, tx_id, function, address, count, raw, status, rtt_us, error, " + rawCodecExpr

	beforeRows, err := db.Query(
		"SELECT "+selectCols+" FROM "+src+
			" WHERE session_id = ? AND (time < ? OR (time = ? AND id <= ?))"+
			" ORDER BY time DESC, id DESC LIMIT ?",
		sessionID, anchorTime, anchorTime, packetID, radius+1,
	)
	if err != nil {
		return nil, err
	}
	before, err := scanContextPackets(beforeRows)
	beforeRows.Close()
	if err != nil {
		return nil, err
	}
	for i, j := 0, len(before)-1; i < j; i, j = i+1, j-1 {
		before[i], before[j] = before[j], before[i]
	}

	afterRows, err := db.Query(
		"SELECT "+selectCols+" FROM "+src+
			" WHERE session_id = ? AND (time > ? OR (time = ? AND id > ?))"+
			" ORDER BY time ASC, id ASC LIMIT ?",
		sessionID, anchorTime, anchorTime, packetID, radius,
	)
	if err != nil {
		return nil, err
	}
	after, err := scanContextPackets(afterRows)
	afterRows.Close()
	if err != nil {
		return nil, err
	}

	out := make([]ContextPacket, 0, len(before)+len(after))
	out = append(out, before...)
	out = append(out, after...)
	return out, nil
}

func scanContextPackets(rows *sql.Rows) ([]ContextPacket, error) {
	var out []ContextPacket
	for rows.Next() {
		var (
			cp    ContextPacket
			t     int64
			reqID int64
			dir   string
			proto string
			slave int
			txID  int
			fn    int
			addr  int
			cnt   int
			raw   []byte
			stat  string
			rtt   int64
			errS  string
			codec string
		)
		if err := rows.Scan(
			&cp.ID, &cp.SessionID, &t, &reqID, &dir, &proto,
			&slave, &txID, &fn, &addr, &cnt, &raw, &stat, &rtt, &errS, &codec,
		); err != nil {
			return nil, err
		}
		p := modbus.Packet{
			Time:      time.UnixMicro(t),
			RequestID: uint64(reqID),
			Direction: dir,
			Mode:      modbus.Mode(proto),
			Slave:     byte(slave),
			TxID:      uint16(txID),
			Function:  modbus.FunctionCode(fn),
			Address:   uint16(addr),
			Count:     uint16(cnt),
			Raw:       raw,
			Status:    stat,
			RTT:       time.Duration(rtt) * time.Microsecond,
			Error:     errS,
		}
		p = decodePacket(p, codec)
		cp.Packet = p
		out = append(out, cp)
	}
	return out, rows.Err()
}
