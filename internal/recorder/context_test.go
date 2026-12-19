package recorder

import (
	"path/filepath"
	"testing"
	"time"

	"modbus-ai-studio/internal/modbus"
)

func TestContextAroundPacketAndRequest(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "context.db")
	rec, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer rec.Close()

	baseTime := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)

	s1, err := rec.Start("session-1", modbus.ModeTCP, "127.0.0.1:502")
	if err != nil {
		t.Fatalf("Start session-1 failed: %v", err)
	}
	for i := 1; i <= 15; i++ {
		dir := "TX"
		if i%2 == 0 {
			dir = "RX"
		}
		rec.Record(s1, modbus.Packet{
			Time:      baseTime.Add(time.Duration(i) * 100 * time.Millisecond),
			RequestID: uint64(100 + i),
			Direction: dir,
			Mode:      modbus.ModeTCP,
			Slave:     1,
			TxID:      uint16(i),
			Function:  modbus.FuncReadHoldingRegisters,
			Address:   0,
			Count:     10,
			Raw:       []byte{0x00, byte(i), 0x00, 0x00, 0x00, 0x06, 0x01, 0x03, 0x00, 0x00, 0x00, 0x0A},
			Status:    "ok",
			RTT:       12 * time.Millisecond,
		})
	}

	s2, err := rec.Start("session-2", modbus.ModeTCP, "127.0.0.1:502")
	if err != nil {
		t.Fatalf("Start session-2 failed: %v", err)
	}
	for i := 1; i <= 4; i++ {
		rec.Record(s2, modbus.Packet{
			Time:      baseTime.Add(time.Duration(20+i) * 100 * time.Millisecond),
			RequestID: uint64(200 + i),
			Direction: "TX",
			Mode:      modbus.ModeTCP,
			Slave:     2,
			TxID:      uint16(i),
			Function:  modbus.FuncReadHoldingRegisters,
			Address:   10,
			Count:     4,
			Raw:       []byte{0x00, byte(i), 0x00, 0x00, 0x00, 0x06, 0x02, 0x03, 0x00, 0x0A, 0x00, 0x04},
			Status:    "ok",
		})
	}
	rec.Flush()

	// Middle packet of session-1 (requestID 108 -> 8th frame): ±5 should yield 11 frames (103..113).
	frames, err := rec.ContextAroundRequest(s1, 108, 5)
	if err != nil {
		t.Fatalf("ContextAroundRequest(108) failed: %v", err)
	}
	if len(frames) != 11 {
		t.Fatalf("expected 11 frames for ±5 window, got %d", len(frames))
	}
	if frames[0].Packet.RequestID != 103 || frames[5].Packet.RequestID != 108 || frames[10].Packet.RequestID != 113 {
		t.Fatalf("unexpected request range: first=%d mid=%d last=%d", frames[0].Packet.RequestID, frames[5].Packet.RequestID, frames[10].Packet.RequestID)
	}
	for i, f := range frames {
		if f.SessionID != s1 {
			t.Fatalf("frame %d leaked from another session: got %d want %d", i, f.SessionID, s1)
		}
		if i > 0 && f.Packet.Time.Before(frames[i-1].Packet.Time) {
			t.Fatalf("frames not sorted chronologically at index %d", i)
		}
	}

	// Direct ContextAroundPacket by SQLite row ID should match.
	anchorID := frames[5].ID
	byID, err := rec.ContextAroundPacket(anchorID, 5)
	if err != nil {
		t.Fatalf("ContextAroundPacket(%d) failed: %v", anchorID, err)
	}
	if len(byID) != 11 || byID[5].ID != anchorID {
		t.Fatalf("expected 11 frames centered on %d, got len=%d center=%d", anchorID, len(byID), byID[5].ID)
	}

	// Boundary clamping at end of session-1 must not leak session-2 packets.
	tail, err := rec.ContextAroundRequest(s1, 114, 5)
	if err != nil {
		t.Fatalf("ContextAroundRequest(114) failed: %v", err)
	}
	if len(tail) != 7 || tail[0].Packet.RequestID != 109 || tail[len(tail)-1].Packet.RequestID != 115 {
		t.Fatalf("unexpected tail window: len=%d first=%d last=%d", len(tail), tail[0].Packet.RequestID, tail[len(tail)-1].Packet.RequestID)
	}

	// Missing packet ID returns error.
	if _, err := rec.ContextAroundPacket(999999, 5); err == nil {
		t.Fatal("expected error for missing packet ID")
	}
}
