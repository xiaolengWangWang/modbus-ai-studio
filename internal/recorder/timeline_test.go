package recorder

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"modbus-ai-studio/internal/diag"
	"modbus-ai-studio/internal/modbus"
	"modbus-ai-studio/internal/transport"
)

func buildTestTCPFrame(srcIP, dstIP [4]byte, srcPort, dstPort uint16, seq, ack uint32, flags byte, payload []byte) []byte {
	eth := make([]byte, 14)
	binary.BigEndian.PutUint16(eth[12:14], 0x0800)
	ip := make([]byte, 20)
	ip[0] = 0x45
	binary.BigEndian.PutUint16(ip[2:4], uint16(40+len(payload)))
	ip[8] = 64
	ip[9] = 6
	copy(ip[12:16], srcIP[:])
	copy(ip[16:20], dstIP[:])
	tcp := make([]byte, 20)
	binary.BigEndian.PutUint16(tcp[0:2], srcPort)
	binary.BigEndian.PutUint16(tcp[2:4], dstPort)
	binary.BigEndian.PutUint32(tcp[4:8], seq)
	binary.BigEndian.PutUint32(tcp[8:12], ack)
	tcp[12] = 5 << 4
	tcp[13] = flags
	out := make([]byte, 0, 54+len(payload))
	out = append(out, eth...)
	out = append(out, ip...)
	out = append(out, tcp...)
	out = append(out, payload...)
	return out
}

func TestLoadDualTrackSessionAndEvidenceFiles(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "dualtrack.db")
	rec, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}

	t0 := time.Date(2026, 12, 19, 10, 30, 0, 0, time.UTC)
	sid, err := rec.StartSession(modbus.ModeTCP, "10.0.0.20:502", 1)
	if err != nil {
		t.Fatalf("StartSession failed: %v", err)
	}

	mbReq := []byte{0x00, 0x01, 0x00, 0x00, 0x00, 0x06, 0x01, 0x03, 0x00, 0x00, 0x00, 0x0A}
	if err := rec.Record(sid, modbus.Packet{
		Time:      t0,
		RequestID: 1,
		Dir:       modbus.DirTX,
		Mode:      modbus.ModeTCP,
		Slave:     1,
		TxID:      1,
		Function:  3,
		Address:   0,
		Count:     10,
		Raw:       mbReq,
		Status:    modbus.StatusSent,
	}); err != nil {
		t.Fatalf("Record TX failed: %v", err)
	}
	if err := rec.Record(sid, modbus.Packet{
		Time:      t0.Add(150 * time.Millisecond),
		RequestID: 1,
		Dir:       modbus.DirRX,
		Mode:      modbus.ModeTCP,
		Slave:     1,
		TxID:      1,
		Function:  3,
		Address:   0,
		Count:     10,
		Status:    modbus.StatusTimeout,
		Err:       errors.New("connection reset by peer"),
	}); err != nil {
		t.Fatalf("Record RX timeout failed: %v", err)
	}

	src := [4]byte{10, 0, 0, 10}
	dst := [4]byte{10, 0, 0, 20}
	txTCP := buildTestTCPFrame(src, dst, 52000, 502, 1000, 1, byte(diag.TCPFlagPSH|diag.TCPFlagACK), mbReq)
	rstTCP := buildTestTCPFrame(dst, src, 502, 52000, 1, 1012, byte(diag.TCPFlagRST|diag.TCPFlagACK), nil)

	if err := rec.Capture(sid, "conn-1", transport.CaptureRecord{
		Time:           t0.Add(2 * time.Millisecond),
		Layer:          "NETWORK",
		Direction:      "TX",
		Raw:            txTCP,
		LinkType:       1,
		OriginalLength: len(txTCP),
	}); err != nil {
		t.Fatalf("Capture TX TCP failed: %v", err)
	}
	if err := rec.Capture(sid, "conn-1", transport.CaptureRecord{
		Time:           t0.Add(40 * time.Millisecond),
		Layer:          "NETWORK",
		Direction:      "RX",
		Raw:            rstTCP,
		LinkType:       1,
		OriginalLength: len(rstTCP),
	}); err != nil {
		t.Fatalf("Capture RST TCP failed: %v", err)
	}
	if err := rec.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}

	rec, err = Open(dbPath)
	if err != nil {
		t.Fatalf("re-Open failed: %v", err)
	}
	defer rec.Close()

	// 1. Load from SQLite session and classify via diag.BuildDualTrackTimeline.
	ctx := context.Background()
	dual, err := rec.LoadDualTrackSession(ctx, dbPath, sid, t0.Add(-time.Second), t0.Add(time.Second), 100)
	if err != nil {
		t.Fatalf("LoadDualTrackSession failed: %v", err)
	}
	if len(dual.AppPackets) != 2 || len(dual.NetworkRecords) != 2 {
		t.Fatalf("expected 2 app packets and 2 network records, got app=%d net=%d", len(dual.AppPackets), len(dual.NetworkRecords))
	}

	in := diag.TimelineInput{SessionID: sid}
	for _, p := range dual.AppPackets {
		var errText string
		if p.Err != nil {
			errText = p.Err.Error()
		}
		in.AppFrames = append(in.AppFrames, diag.TimelineAppFrame{
			Timestamp: p.Time,
			Direction: string(p.Dir),
			RequestID: p.RequestID,
			Slave:     p.Slave,
			Function:  uint8(p.Function),
			Address:   p.Address,
			Count:     p.Count,
			Status:    string(p.Status),
			RTT:       p.RTT,
			ErrText:   errText,
			Raw:       p.Raw,
		})
	}
	for _, nr := range dual.NetworkRecords {
		in.NetworkFrames = append(in.NetworkFrames, diag.TimelineNetworkFrame{
			Timestamp:      nr.Time,
			Direction:      nr.Direction,
			LinkType:       nr.LinkType,
			OriginalLength: nr.OriginalLength,
			Detail:         nr.Detail,
			Raw:            nr.Raw,
		})
	}
	tl := diag.BuildDualTrackTimeline(in)
	if tl.Verdict != diag.VerdictNetworkRST || tl.RSTCount != 1 {
		t.Fatalf("expected VerdictNetworkRST from SQLite dual-track load, got verdict=%s rst=%d", tl.Verdict, tl.RSTCount)
	}

	// 2. Write a verified EVR1 .mbraw file + export .pcapng and verify LoadDualTrackEvidenceFiles.
	mbrawPath := filepath.Join(dir, "session.mbraw")
	pcapngPath := filepath.Join(dir, "session.pcapng")

	var evrBuf bytes.Buffer
	volUID, fileUID, capUID := newEvidenceUID(), newEvidenceUID(), newEvidenceUID()
	evrBuf.Write(evrHeader(volUID, fileUID, t0.UnixMilli()))
	if err := evrWriteRecord(&evrBuf, newEvidenceUID(), capUID, 1, t0.UnixNano(), 1, mbReq); err != nil {
		t.Fatalf("evrWriteRecord failed: %v", err)
	}
	if err := os.WriteFile(mbrawPath, evrBuf.Bytes(), 0o600); err != nil {
		t.Fatalf("write .mbraw failed: %v", err)
	}
	if _, err := ExportPCAPNG(ctx, dbPath, pcapngPath); err != nil {
		t.Fatalf("ExportPCAPNG failed: %v", err)
	}

	offline, err := LoadDualTrackEvidenceFiles(ctx, mbrawPath, pcapngPath, 100)
	if err != nil {
		t.Fatalf("LoadDualTrackEvidenceFiles failed: %v", err)
	}
	if len(offline.EVRFrames) != 1 || len(offline.NetworkRecords) != 2 {
		t.Fatalf("expected 1 EVR frame and 2 PCAPNG frames, got evr=%d net=%d", len(offline.EVRFrames), len(offline.NetworkRecords))
	}

	offIn := diag.TimelineInput{SessionID: sid}
	for _, ef := range offline.EVRFrames {
		offIn.AppFrames = append(offIn.AppFrames, diag.TimelineAppFrame{
			Timestamp:  ef.Timestamp,
			Direction:  ef.Direction,
			CaptureUID: ef.CaptureUID,
			Raw:        ef.Raw,
		})
	}
	for _, nr := range offline.NetworkRecords {
		offIn.NetworkFrames = append(offIn.NetworkFrames, diag.TimelineNetworkFrame{
			Timestamp:      nr.Time,
			Direction:      nr.Direction,
			LinkType:       nr.LinkType,
			OriginalLength: nr.OriginalLength,
			Raw:            nr.Raw,
		})
	}
	offTL := diag.BuildDualTrackTimeline(offIn)
	if offTL.TCPCount != 2 || offTL.RSTCount != 1 || !strings.Contains(offTL.FormatReport(), "EVR 原始帧") {
		t.Fatalf("unexpected offline dual-track timeline: tcp=%d rst=%d report:\n%s", offTL.TCPCount, offTL.RSTCount, offTL.FormatReport())
	}
}
