package recorder

import (
	"database/sql"
	"encoding/binary"
	"time"

	"modbus-ai-studio/internal/modbus"
)

// A write, a verification read attempt, and the final engineering verdict share
// group_id. (session_id, connection_id, request_id) locates their wire frames,
// including when the send and response fall in different rotated files.
const controlSchema = `
CREATE TABLE IF NOT EXISTS control_exchanges (
	id INTEGER PRIMARY KEY,
	session_id INTEGER NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
	connection_id TEXT NOT NULL, group_id TEXT NOT NULL, request_id INTEGER NOT NULL,
	kind TEXT NOT NULL, function INTEGER, slave INTEGER, address INTEGER, count INTEGER,
	command_value BLOB, readback_value BLOB,
	sent_at INTEGER, feedback_at INTEGER, updated_at INTEGER NOT NULL,
	status TEXT NOT NULL, error TEXT, rtt_us INTEGER,
	UNIQUE(session_id, connection_id, group_id, request_id)
);
CREATE INDEX IF NOT EXISTS control_exchanges_time ON control_exchanges(updated_at);
`

type controlResult struct {
	connection, group, verdict, detail string
	time                               time.Time
}

// RecordControlResult queues the final verdict after all attempts that produced it.
func (r *Recorder) RecordControlResult(session int64, connection, group, result, detail string) error {
	return r.enqueue(item{session: session, controlResult: &controlResult{connection, group, result, detail, time.Now()}})
}

func (v *controlResult) insert(tx *sql.Tx, session int64) error {
	_, err := tx.Exec(`INSERT INTO control_exchanges
		(session_id,connection_id,group_id,request_id,kind,updated_at,status,error)
		VALUES(?,?,?,0,'VERDICT',?,?,NULLIF(?,''))`, session, v.connection, v.group, v.time.UnixMicro(), v.verdict, v.detail)
	return err
}

func packetPDU(mode modbus.Mode, raw []byte) []byte {
	switch {
	case mode == modbus.ModeTCP && len(raw) > 7:
		return raw[7:]
	case mode.IsASCII():
		frame, _, err := modbus.ParseASCII(raw)
		if err == nil && len(frame) > 1 {
			return frame[1:]
		}
	case mode != modbus.ModeTCP && len(raw) > 3:
		return raw[1 : len(raw)-2]
	}
	return nil
}

// writeFields extracts the encoded value (packed bits or big-endian words).
// File records have multiple independent addresses, so retain their parameter list.
func writeFields(p modbus.Packet, raw []byte) (address, count any, value []byte) {
	address, count = p.Address, p.Count
	pdu := packetPDU(p.Mode, raw)
	switch p.Function {
	case modbus.FuncWriteSingleCoil, modbus.FuncWriteSingleRegister:
		if len(pdu) == 5 {
			return p.Address, 1, pdu[3:5]
		}
	case modbus.FuncWriteMultipleCoils, modbus.FuncWriteMultipleRegisters:
		if len(pdu) >= 6 {
			return p.Address, binary.BigEndian.Uint16(pdu[3:]), pdu[6:]
		}
	case modbus.FuncMaskWriteRegister:
		if len(pdu) == 7 {
			return p.Address, 1, pdu[3:]
		}
	case modbus.FuncReadWriteMultipleRegs:
		if len(pdu) >= 10 {
			return binary.BigEndian.Uint16(pdu[5:]), binary.BigEndian.Uint16(pdu[7:]), pdu[10:]
		}
	default:
		if len(pdu) > 1 {
			return nil, nil, pdu[1:]
		}
	}
	return
}

func (r *Recorder) recordControl(tx *sql.Tx, session int64, p modbus.Packet, key txKey) error {
	kind := "WRITE"
	switch {
	case p.Function.IsWrite(), p.Function == modbus.FuncWriteFileRecord,
		p.Function == modbus.FuncMaskWriteRegister, p.Function == modbus.FuncReadWriteMultipleRegs, p.ControlCommand:
	case p.ControlGroup != "" && p.Function.IsRead():
		kind = "READBACK"
		if p.ControlBaseline {
			kind = "BASELINE"
		}
	default:
		return nil
	}
	// Unmatched frames are still in packets, but cannot establish a write outcome.
	switch p.Status {
	case modbus.StatusLate, modbus.StatusUnexpected, modbus.StatusParseError:
		return nil
	}
	var sent, feedback any
	var command, readback []byte
	var address, count any = p.Address, p.Count
	var request []byte
	at := p.Time.UnixMicro()
	if p.Dir == modbus.DirTX {
		request, sent = p.Raw, at
	} else {
		if f, ok := r.sent.get(key); ok {
			request, sent = f.raw, f.time
		}
		if len(p.Raw) != 0 {
			feedback = at
		}
		if kind != "WRITE" && p.Status == modbus.StatusSuccess {
			pdu := packetPDU(p.Mode, p.Raw)
			if len(pdu) >= 2 {
				readback = pdu[2:]
			}
		}
	}
	if kind == "WRITE" && len(request) != 0 {
		address, count, command = writeFields(p, request)
	}
	var detail any
	if p.Err != nil {
		detail = p.Err.Error()
	}
	_, err := tx.Exec(`INSERT INTO control_exchanges
		(session_id,connection_id,group_id,request_id,kind,function,slave,address,count,command_value,
		 readback_value,sent_at,feedback_at,updated_at,status,error,rtt_us)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(session_id,connection_id,group_id,request_id) DO UPDATE SET
		 readback_value=excluded.readback_value,feedback_at=excluded.feedback_at,updated_at=excluded.updated_at,
		 status=excluded.status,error=excluded.error,rtt_us=excluded.rtt_us`,
		session, p.ConnectionID, p.ControlGroup, p.RequestID, kind, p.Function, p.Slave, address, count,
		command, readback, sent, feedback, at, p.Status, detail, p.RTT.Microseconds())
	return err
}

// Explicit columns keep upgraded files readable when ALTER TABLE appended
// optional fields in a different order from a freshly created database.
func packetSource(db *sql.DB) (string, error) {
	var separate bool
	if err := db.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='control_packets')").Scan(&separate); err != nil {
		return "", err
	}
	if !separate {
		return "(SELECT *,0 AS is_control FROM packets)", nil
	}
	const fields = "id,session_id,time,request_id,direction,protocol,slave,tx_id,function,address,count,raw,status,rtt_us,error"
	cols, err := databaseColumns(db, "packets")
	if err != nil {
		return "", err
	}
	shared := fields
	for _, name := range []string{"connection_id", "raw_codec"} {
		if cols[name] {
			shared += "," + name
		}
	}
	return "(SELECT " + shared + ",0 AS is_control FROM packets UNION ALL SELECT " + shared + ",1 AS is_control FROM control_packets)", nil
}
