package diag

import (
	"testing"
	"time"

	"modbus-ai-studio/internal/modbus"
	"modbus-ai-studio/internal/points"
)

func TestHealthPacketReplay(t *testing.T) {
	var live, replay LinkProfiler
	observe := func(dir modbus.Direction, status modbus.Status, id uint64) {
		p := modbus.Packet{Dir: dir, Slave: 2, Function: 3, Status: status, RequestID: id, RTT: time.Duration(id) * time.Millisecond}
		live.ObservePacket(p)
		if e, ok := PacketEvent(p); ok {
			e.Apply(&replay)
		}
	}
	observe(modbus.DirTX, modbus.StatusSent, 1)
	observe(modbus.DirRX, modbus.StatusTimeout, 1)
	observe(modbus.DirRX, modbus.StatusLate, 1)
	observe(modbus.DirRX, modbus.StatusUnexpected, 0)
	observe(modbus.DirRX, modbus.StatusSuccess, 0)
	observe(modbus.DirRX, modbus.StatusParseError, 2)
	for i := uint64(2); i <= 5; i++ {
		observe(modbus.DirRX, modbus.StatusSuccess, i)
	}
	for _, r := range []LinkHealthReport{live.Snapshot(), replay.Snapshot()} {
		if r.Grade != "需关注" || r.Late != 1 || r.Unexpected != 1 || len(r.Profiles) != 1 {
			t.Fatal(r)
		}
		p := r.Profiles[0]
		if p.Attempts != 5 || p.Success != 4 || p.Timeouts != 1 || p.P50 != 3*time.Millisecond || p.P95 != 5*time.Millisecond {
			t.Fatal(p)
		}
	}
}

func TestChecklistExactReadAndDefinitionChange(t *testing.T) {
	p := points.Point{Area: modbus.AreaHoldingRegisters, Type: modbus.TypeUint64, Order: modbus.OrderABCDEFGH, Scale: 1}
	at := time.Now()
	regs := []uint16{65535, 65535, 65535, 65535}
	s := CachedPoint("A", 1, p, regs, at, 0, "")
	if s.Point.ScaledText != "18446744073709551615" || s.Point.Quality != "ok" {
		t.Fatal(s)
	}
	regs[3]--
	changed := []ChecklistSample{CachedPoint("A", 1, p, regs, at.Add(time.Second), 0, "")}
	MarkUnchanged(changed, []ChecklistSample{s})
	if changed[0].Unchanged || s.Point.RawRegs[3] != 65535 {
		t.Fatal(changed)
	}
	next := []ChecklistSample{s}
	next[0].LastOK = at.Add(time.Second)
	next[0].Point.Scale = 2
	MarkUnchanged(next, []ChecklistSample{s})
	if next[0].Unchanged {
		t.Fatal("comparison across scale change")
	}
}
