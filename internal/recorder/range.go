package recorder

import (
	"database/sql"
	"errors"
	"fmt"
	"time"

	"modbus-ai-studio/internal/modbus"
)

// PacketsRangeFile reads the first limit packets within the inclusive time
// range. truncated is true when more packets exist within that range.
func (r *Recorder) PacketsRangeFile(path string, session int64, start, end time.Time, limit int) (out []modbus.Packet, truncated bool, err error) {
	if limit <= 0 || end.Before(start) {
		return nil, false, fmt.Errorf("无效的时间范围或数量上限")
	}
	db, err := readDatabase(path)
	if err != nil {
		return nil, false, err
	}
	defer db.Close()
	columns, err := databaseColumns(db, "packets")
	if err != nil {
		return nil, false, err
	}
	connection, codec := "''", "0"
	if columns["connection_id"] {
		connection = "connection_id"
	}
	if columns["raw_codec"] {
		codec = "raw_codec"
	}
	source, err := packetSource(db)
	if err != nil {
		return nil, false, err
	}
	rows, err := db.Query(`SELECT time, request_id, direction, protocol, slave, tx_id, function, address, count, raw,
		status, rtt_us, error, `+connection+`, `+codec+`,is_control FROM `+source+` WHERE session_id = ? AND time >= ? AND time <= ? ORDER BY time,id,is_control LIMIT ?`, session, start.UnixMicro(), end.UnixMicro(), limit+1)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	for rows.Next() {
		if len(out) == limit {
			truncated = true
			break
		}
		var p modbus.Packet
		var t, rtt int64
		var fn byte
		var c int
		var e sql.NullString
		if err := rows.Scan(&t, &p.RequestID, &p.Dir, &p.Mode, &p.Slave, &p.TxID, &fn, &p.Address, &p.Count, &p.Raw, &p.Status, &rtt, &e, &p.ConnectionID, &c, &p.ControlCommand); err != nil {
			return nil, false, err
		}
		p.Function = modbus.FunctionCode(fn)
		p.Raw, err = decodePacket(p, c)
		if err != nil {
			return nil, false, fmt.Errorf("读取会话 %d 的报文：%w", session, err)
		}
		p.Time, p.RTT = time.UnixMicro(t), time.Duration(rtt)*time.Microsecond
		if e.Valid {
			p.Err = errors.New(e.String)
		}
		out = append(out, p)
	}
	return out, truncated, rows.Err()
}
