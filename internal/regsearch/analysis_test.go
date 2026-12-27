package regsearch

import (
	"context"
	"strings"
	"testing"
	"time"

	"modbus-ai-studio/internal/modbus"
)

func TestDiscoverSlavesOnly(t *testing.T) {
	fc := &fakeClient{
		slaves: map[byte]*fakeSlave{
			2: {regs: map[modbus.Area]map[uint16]uint16{modbus.AreaHoldingRegisters: {0: 100}}},
			5: {regs: map[modbus.Area]map[uint16]uint16{modbus.AreaHoldingRegisters: {0: 200}}},
		},
	}
	snap, err := Discover(context.Background(), fc, DiscoverSpec{
		SlavesOnly:   true,
		FromSlave:    1,
		ToSlave:      6,
		SlaveTimeout: 50 * time.Millisecond,
	}, nil)
	if err != nil {
		t.Fatalf("Discover SlavesOnly failed: %v", err)
	}
	if len(snap.SlaveHits) != 2 || snap.SlaveHits[0].Slave != 2 || snap.SlaveHits[1].Slave != 5 {
		t.Fatalf("unexpected slaveHits: %+v", snap.SlaveHits)
	}
	if len(snap.Entries) != 0 || CanResume(snap) {
		t.Fatalf("SlavesOnly should not scan Stage 2 entries or mark resumable: entries=%d canResume=%v", len(snap.Entries), CanResume(snap))
	}
}

func TestResumeMergesAndCompletes(t *testing.T) {
	hr := make(map[uint16]uint16, 20)
	for i := uint16(0); i < 20; i++ {
		hr[i] = i + 1
	}
	fc := &fakeClient{slaves: map[byte]*fakeSlave{1: {regs: map[modbus.Area]map[uint16]uint16{modbus.AreaHoldingRegisters: hr}}}}

	prev := Snapshot{
		Version: SnapshotVersion,
		Spec: SearchSpec{
			Slaves:    []byte{1},
			Areas:     []modbus.Area{modbus.AreaHoldingRegisters},
			Mode:      ModeSegmented,
			Ranges:    []AddrRange{{Start: 0, Count: 20}},
			ChunkRegs: 10,
		},
		Cursor: &Cursor{Slave: 1, Area: modbus.AreaHoldingRegisters, NextOffset: 10},
		Entries: []RegisterEntry{
			{Slave: 1, Area: modbus.AreaHoldingRegisters, AreaName: "4x", Offset: 0, Ref: "40001", Status: "ok", Raw: 1},
		},
		Summary: Summary{SlavesScanned: 1, Requests: 1, ReadableEntries: 1, NonZeroEntries: 1, Canceled: true},
	}
	if !CanResume(prev) {
		t.Fatal("expected prev snapshot to be resumable")
	}

	merged, err := Resume(context.Background(), fc, prev, 100*time.Millisecond, nil)
	if err != nil {
		t.Fatalf("Resume failed: %v", err)
	}
	if CanResume(merged) {
		t.Fatal("expected merged snapshot to be complete")
	}
	if len(merged.Entries) != 11 { // 1 from prev + 10 from offsets 10..19
		t.Fatalf("expected 11 merged entries, got %d", len(merged.Entries))
	}
}

func TestDecodeAtRegistersAndBits(t *testing.T) {
	snap := Snapshot{
		Entries: []RegisterEntry{
			// FLOAT32(23.5) ABCD = 0x41BC, 0x0000
			{Slave: 1, Area: modbus.AreaHoldingRegisters, Offset: 10, Status: "ok", Raw: 0x41BC},
			{Slave: 1, Area: modbus.AreaHoldingRegisters, Offset: 11, Status: "ok", Raw: 0x0000},
			{Slave: 1, Area: modbus.AreaHoldingRegisters, Offset: 12, Status: "ok", Raw: 0x4142}, // "AB"
			{Slave: 1, Area: modbus.AreaHoldingRegisters, Offset: 13, Status: "ok", Raw: 0x4344}, // "CD"
			{Slave: 1, Area: modbus.AreaCoils, Offset: 0, Status: "ok", Raw: 1},
			{Slave: 1, Area: modbus.AreaCoils, Offset: 1, Status: "ok", Raw: 0},
			{Slave: 1, Area: modbus.AreaCoils, Offset: 2, Status: "ok", Raw: 1},
		},
	}
	items := DecodeAt(snap, 1, modbus.AreaHoldingRegisters, 10)
	joined := ""
	for _, it := range items {
		joined += it.Label + "=" + it.Value + "\n"
	}
	if !strings.Contains(joined, "FLOAT32 (ABCD / CDAB)=23.5 /") {
		t.Fatalf("expected FLOAT32 23.5 preview, got:\n%s", joined)
	}
	if !strings.Contains(joined, "Hex=0x41BC") || !strings.Contains(joined, "16位二进制=0100 0001 1011 1100") {
		t.Fatalf("missing Hex or Binary16 preview:\n%s", joined)
	}
	if !strings.Contains(joined, "4字 ASCII (AB)=") {
		t.Fatalf("missing 4-word ASCII preview:\n%s", joined)
	}

	bitItems := DecodeAt(snap, 1, modbus.AreaCoils, 0)
	if len(bitItems) < 3 || bitItems[0].Value != "1 (ON)" || !strings.Contains(bitItems[2].Value, "101 (0x05)") {
		t.Fatalf("unexpected bit decode preview: %+v", bitItems)
	}
}

func TestSortFilterViewAndBuildReadPlans(t *testing.T) {
	view := FilterView{
		Filter: FilterSpec{Preset: "usable", Usable: true},
		Entries: []RegisterEntry{
			{Slave: 1, Area: modbus.AreaHoldingRegisters, AreaName: "4x", Offset: 2, Status: "ok", Raw: 50},
			{Slave: 1, Area: modbus.AreaHoldingRegisters, AreaName: "4x", Offset: 0, Status: "ok", Raw: 200},
			{Slave: 1, Area: modbus.AreaHoldingRegisters, AreaName: "4x", Offset: 1, Status: "ok", Raw: 100},
			{Slave: 1, Area: modbus.AreaHoldingRegisters, AreaName: "4x", Offset: 50, Status: "ok", Raw: 300},
			{Slave: 2, Area: modbus.AreaInputRegisters, AreaName: "3x", Offset: 10, Status: "ok", Raw: 400},
		},
	}

	SortFilterView(&view, "value", true)
	if view.Entries[0].Raw != 400 || view.Entries[len(view.Entries)-1].Raw != 50 {
		t.Fatalf("descending value sort failed: %+v", view.Entries)
	}

	plans := BuildReadPlans(view, 16)
	if len(plans) != 3 {
		t.Fatalf("expected 3 merged read plans (S1 0..2, S1 50..50, S2 10..10), got %d: %+v", len(plans), plans)
	}
	if plans[0].Slave != 1 || plans[0].Start != 0 || plans[0].Count != 3 {
		t.Fatalf("unexpected first plan: %+v", plans[0])
	}
	if plans[1].Slave != 1 || plans[1].Start != 50 || plans[1].Count != 1 {
		t.Fatalf("unexpected second plan: %+v", plans[1])
	}
	if plans[2].Slave != 2 || plans[2].Area != modbus.AreaInputRegisters || plans[2].Start != 10 || plans[2].Count != 1 {
		t.Fatalf("unexpected third plan: %+v", plans[2])
	}
}

func TestFormatElapsedAndETA(t *testing.T) {
	got := FormatElapsedAndETA(10*time.Second, 25, 100)
	if !strings.Contains(got, "已用 10s") || !strings.Contains(got, "预计剩余 30s") {
		t.Fatalf("unexpected ETA text: %q", got)
	}
	done := FormatElapsedAndETA(75*time.Second, 100, 100)
	if done != "已用 1m15s" {
		t.Fatalf("unexpected completed duration text: %q", done)
	}
}
