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
	return r.contextAroundPacketLocked(db, packetID, -1, radius)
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

	source, err := packetSource(db)
	if err != nil {
		return nil, err
	}
	var packetID int64
	var isControl int
	if sessionID > 0 {
		err = db.QueryRow(
			"SELECT id, is_control FROM "+source+" WHERE session_id = ? AND request_id = ? ORDER BY is_control ASC, time DESC, id DESC LIMIT 1",
			sessionID, int64(requestID),
		).Scan(&packetID, &isControl)
	} else {
		err = db.QueryRow(
			"SELECT id, is_control FROM "+source+" WHERE request_id = ? ORDER BY is_control ASC, time DESC, id DESC LIMIT 1",
			int64(requestID),
		).Scan(&packetID, &isControl)
	}
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("request %d not found", requestID)
		}
		return nil, err
	}
	return r.contextAroundPacketLocked(db, packetID, isControl, radius)
}

func (r *Recorder) contextAroundPacketLocked(db *sql.DB, packetID int64, anchorIsControl int, radius int) ([]ContextPacket, error) {
	source, err := packetSource(db)
	if err != nil {
		return nil, err
	}

	var sessionID, anchorTime int64
	var isControl int
	if anchorIsControl >= 0 {
		err = db.QueryRow(
			"SELECT session_id, time, is_control FROM "+source+" WHERE id = ? AND is_control = ? LIMIT 1",
			packetID, anchorIsControl,
		).Scan(&sessionID, &anchorTime, &isControl)
	} else {
		err = db.QueryRow(
			"SELECT session_id, time, is_control FROM "+source+" WHERE id = ? ORDER BY is_control ASC LIMIT 1",
			packetID,
		).Scan(&sessionID, &anchorTime, &isControl)
	}
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("packet %d not found", packetID)
		}
		return nil, err
	}

	columns, err := databaseColumns(db, "packets")
	if err != nil {
		return nil, err
	}
	connection, codec := "''", "0"
	if columns["connection_id"] {
		connection = "connection_id"
	}
	if columns["raw_codec"] {
		codec = "raw_codec"
	}
	selectCols := "id, session_id, time, request_id, direction, protocol, slave, tx_id, function, address, count, raw, status, rtt_us, error, " + connection + ", " + codec + ", is_control"

	beforeRows, err := db.Query(
		"SELECT "+selectCols+" FROM "+source+
			" WHERE session_id = ? AND (time < ? OR (time = ? AND (id < ? OR (id = ? AND is_control <= ?))))"+
			" ORDER BY time DESC, id DESC, is_control DESC LIMIT ?",
		sessionID, anchorTime, anchorTime, packetID, packetID, isControl, radius+1,
	)
	if err != nil {
		return nil, err
	}
	before, err := scanContextPackets(beforeRows, sessionID)
	beforeRows.Close()
	if err != nil {
		return nil, err
	}
	for i, j := 0, len(before)-1; i < j; i, j = i+1, j-1 {
		before[i], before[j] = before[j], before[i]
	}

	afterRows, err := db.Query(
		"SELECT "+selectCols+" FROM "+source+
			" WHERE session_id = ? AND (time > ? OR (time = ? AND (id > ? OR (id = ? AND is_control > ?))))"+
			" ORDER BY time ASC, id ASC, is_control ASC LIMIT ?",
		sessionID, anchorTime, anchorTime, packetID, packetID, isControl, radius,
	)
	if err != nil {
		return nil, err
	}
	after, err := scanContextPackets(afterRows, sessionID)
	afterRows.Close()
	if err != nil {
		return nil, err
	}

	out := make([]ContextPacket, 0, len(before)+len(after))
	out = append(out, before...)
	out = append(out, after...)
	return out, nil
}

func scanContextPackets(rows *sql.Rows, sessionID int64) ([]ContextPacket, error) {
	var out []ContextPacket
	for rows.Next() {
		var (
			cp   ContextPacket
			p    modbus.Packet
			t    int64
			rtt  int64
			fn   byte
			c    int
			errS sql.NullString
		)
		if err := rows.Scan(
			&cp.ID, &cp.SessionID, &t, &p.RequestID, &p.Dir, &p.Mode,
			&p.Slave, &p.TxID, &fn, &p.Address, &p.Count, &p.Raw,
			&p.Status, &rtt, &errS, &p.ConnectionID, &c, &p.ControlCommand,
		); err != nil {
			return nil, err
		}
		p.Function = modbus.FunctionCode(fn)
		raw, err := decodePacket(p, c)
		if err != nil {
			return nil, fmt.Errorf("读取会话 %d 的报文：%w", sessionID, err)
		}
		p.Raw = raw
		p.Time = time.UnixMicro(t)
		p.RTT = time.Duration(rtt) * time.Microsecond
		if errS.Valid {
			p.Err = errors.New(errS.String)
		}
		cp.Packet = p
		out = append(out, cp)
	}
	return out, rows.Err()
}
