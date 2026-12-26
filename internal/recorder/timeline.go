package recorder

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"time"

	"modbus-ai-studio/internal/modbus"
	"modbus-ai-studio/internal/transport"
)

const defaultDualTrackLimit = 2000

var errDualTrackLimit = errors.New("dual-track limit reached")

// EVRFrame holds a verified application-layer raw frame loaded from an EVR1 .mbraw file.
type EVRFrame struct {
	CaptureUID string
	Seq        uint64
	Timestamp  time.Time
	Direction  string
	Raw        []byte
	SHA256     string
}

// DualTrackCapture bundles application-layer packets (or EVR1 .mbraw frames)
// alongside network-layer PCAPNG / capture_blocks records for dual-track alignment.
type DualTrackCapture struct {
	SessionID      int64
	From           time.Time
	To             time.Time
	AppPackets     []modbus.Packet
	EVRFrames      []EVRFrame
	NetworkRecords []transport.CaptureRecord
	Truncated      bool
}

// LoadDualTrackSession loads both application-layer Modbus packets and
// network-layer capture records for a session from a SQLite recording file.
// When from and to are zero, up to limit records from the session are loaded.
func (r *Recorder) LoadDualTrackSession(ctx context.Context, path string, session int64, from, to time.Time, limit int) (DualTrackCapture, error) {
	if r == nil {
		return DualTrackCapture{}, errors.New("recorder is nil")
	}
	if path == "" {
		r.readMu.RLock()
		path = r.path
		r.readMu.RUnlock()
	}
	if path == "" {
		return DualTrackCapture{}, errors.New("recorder path is empty")
	}
	if session <= 0 {
		return DualTrackCapture{}, fmt.Errorf("invalid session id %d", session)
	}
	if limit <= 0 {
		limit = defaultDualTrackLimit
	}
	if err := ctx.Err(); err != nil {
		return DualTrackCapture{}, err
	}

	appPkts, truncated, err := loadSessionPacketsFile(ctx, path, session, from, to, limit)
	if err != nil {
		return DualTrackCapture{}, err
	}

	hasRange := !from.IsZero() && !to.IsZero()
	var netRecs []transport.CaptureRecord
	err = r.WalkCapturesFile(path, session, func(_ string, rec transport.CaptureRecord) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if rec.Layer != "NETWORK" {
			return nil
		}
		if hasRange && (rec.Time.Before(from) || rec.Time.After(to)) {
			return nil
		}
		if len(netRecs) >= limit {
			truncated = true
			return errDualTrackLimit
		}
		rec.Raw = append([]byte(nil), rec.Raw...)
		netRecs = append(netRecs, rec)
		return nil
	})
	if err != nil && !errors.Is(err, errDualTrackLimit) {
		return DualTrackCapture{}, err
	}

	return DualTrackCapture{
		SessionID:      session,
		From:           from,
		To:             to,
		AppPackets:     appPkts,
		NetworkRecords: netRecs,
		Truncated:      truncated,
	}, nil
}

func loadSessionPacketsFile(ctx context.Context, path string, session int64, from, to time.Time, limit int) ([]modbus.Packet, bool, error) {
	db, err := readDatabase(path)
	if err != nil {
		return nil, false, err
	}
	defer db.Close()

	columns, err := databaseColumns(db, "packets")
	if err != nil {
		return nil, false, err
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
		return nil, false, err
	}

	args := []any{session}
	where := "WHERE session_id = ?"
	if !from.IsZero() && !to.IsZero() {
		where += " AND time >= ? AND time <= ?"
		args = append(args, from.UnixMicro(), to.UnixMicro())
	}
	args = append(args, limit+1)

	query := `SELECT time, request_id, direction, protocol, slave, tx_id, function, address, count, raw,
		status, rtt_us, error, ` + connectionColumn + `, ` + codecColumn + `, is_control FROM ` + source + ` ` + where + ` ORDER BY time ASC, id ASC, is_control ASC LIMIT ?`

	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()

	var out []modbus.Packet
	truncated := false
	for rows.Next() {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		var p modbus.Packet
		var t, rtt int64
		var fn byte
		var codec int
		var e sql.NullString
		if err := rows.Scan(&t, &p.RequestID, &p.Dir, &p.Mode, &p.Slave, &p.TxID, &fn, &p.Address, &p.Count, &p.Raw,
			&p.Status, &rtt, &e, &p.ConnectionID, &codec, &p.ControlCommand); err != nil {
			return nil, false, err
		}
		if len(out) >= limit {
			truncated = true
			break
		}
		p.Function = modbus.FunctionCode(fn)
		if p.Raw, err = decodePacket(p, codec); err != nil {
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

// LoadDualTrackEvidenceFiles loads verified records directly from an offline
// EVR1 .mbraw file and/or a PCAPNG file for dual-track forensic alignment.
func LoadDualTrackEvidenceFiles(ctx context.Context, mbrawPath, pcapngPath string, limit int) (DualTrackCapture, error) {
	if mbrawPath == "" && pcapngPath == "" {
		return DualTrackCapture{}, errors.New("at least one of mbrawPath or pcapngPath is required")
	}
	if limit <= 0 {
		limit = defaultDualTrackLimit
	}

	var out DualTrackCapture

	if mbrawPath != "" {
		f, err := os.Open(mbrawPath)
		if err != nil {
			return DualTrackCapture{}, err
		}
		_, scanErr := ScanEVR1(ctx, mbrawPath, func(idx EVRIndex) error {
			if len(out.EVRFrames) >= limit {
				out.Truncated = true
				return errDualTrackLimit
			}
			raw := make([]byte, idx.RawLen)
			if _, err := f.ReadAt(raw, idx.FileOffset); err != nil {
				return err
			}
			out.EVRFrames = append(out.EVRFrames, EVRFrame{
				CaptureUID: idx.CaptureUID,
				Seq:        idx.Seq,
				Timestamp:  time.Unix(0, idx.CapturedAtNS),
				Direction:  evrDirectionLabel(idx.Direction),
				Raw:        raw,
				SHA256:     idx.SHA256,
			})
			return nil
		})
		f.Close()
		if scanErr != nil && !errors.Is(scanErr, errDualTrackLimit) {
			return DualTrackCapture{}, fmt.Errorf("scan .mbraw: %w", scanErr)
		}
	}

	if pcapngPath != "" {
		f, err := os.Open(pcapngPath)
		if err != nil {
			return DualTrackCapture{}, err
		}
		_, scanErr := ScanPCAPNG(ctx, pcapngPath, func(idx PCAPNGIndex) error {
			if len(out.NetworkRecords) >= limit {
				out.Truncated = true
				return errDualTrackLimit
			}
			raw := make([]byte, idx.CapturedLen)
			if _, err := f.ReadAt(raw, idx.PayloadOffset); err != nil {
				return err
			}
			out.NetworkRecords = append(out.NetworkRecords, transport.CaptureRecord{
				Time:           time.Unix(0, int64(idx.TimestampNS)),
				Layer:          "NETWORK",
				Direction:      "NET",
				Raw:            raw,
				LinkType:       int(idx.LinkType),
				OriginalLength: int(idx.OriginalLen),
			})
			return nil
		})
		f.Close()
		if scanErr != nil && !errors.Is(scanErr, errDualTrackLimit) {
			return DualTrackCapture{}, fmt.Errorf("scan .pcapng: %w", scanErr)
		}
	}

	return out, nil
}

func evrDirectionLabel(dir byte) string {
	switch dir {
	case 1:
		return "TX"
	case 2:
		return "RX"
	default:
		return "STATUS"
	}
}
