package diag

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"testing"
	"time"
)

func TestSnapshotStoreBoundedEvictionAndPinnedBaseline(t *testing.T) {
	store := NewSnapshotStore(3)
	t0 := time.Date(2026, 12, 17, 15, 0, 0, 0, time.UTC)

	s1 := store.Capture("调阀前基准", SnapshotSourceManual, []SnapshotItem{
		{Key: PointKey{SlaveID: 1, Area: "holding", Offset: 0, Name: "供温"}, RawRegs: []uint16{0x00FA}, ScaledText: "25.0"},
	}, t0)
	if err := store.SetBaseline(s1.ID); err != nil {
		t.Fatalf("SetBaseline failed: %v", err)
	}

	s2 := store.Capture("快照2", SnapshotSourceManual, nil, t0.Add(time.Second))
	s3 := store.Capture("快照3", SnapshotSourceBeforeWrite, nil, t0.Add(2*time.Second))
	s4 := store.Capture("快照4", SnapshotSourceManual, nil, t0.Add(3*time.Second))

	// s1 is pinned baseline, so s2 (oldest unpinned) must be evicted; s1, s3, s4 remain.
	if _, ok := store.Get(s1.ID); !ok {
		t.Fatal("pinned baseline snapshot s1 must not be evicted")
	}
	if _, ok := store.Get(s2.ID); ok {
		t.Fatal("oldest unpinned snapshot s2 should have been evicted")
	}
	if _, ok := store.Get(s3.ID); !ok {
		t.Fatal("snapshot s3 should still exist")
	}
	if _, ok := store.Get(s4.ID); !ok {
		t.Fatal("snapshot s4 should still exist")
	}

	list := store.List()
	if len(list) != 3 || list[0].ID != s4.ID || list[2].ID != s1.ID {
		t.Fatalf("unexpected newest-first snapshot order: %+v", list)
	}

	base, ok := store.Baseline()
	if !ok || base.ID != s1.ID {
		t.Fatalf("expected baseline %s, got (%s, %v)", s1.ID, base.ID, ok)
	}
}

func TestDiffSnapshotsFilteringHexAndDelta(t *testing.T) {
	store := NewSnapshotStore(10)
	t0 := time.Date(2026, 12, 17, 15, 10, 0, 0, time.UTC)

	kTemp := PointKey{SlaveID: 1, Area: "holding", Offset: 0, Name: "一网供温"}
	kPress := PointKey{SlaveID: 1, Area: "holding", Offset: 2, Name: "一网压力"}
	kValve := PointKey{SlaveID: 1, Area: "holding", Offset: 4, Name: "阀门开度"}
	kOld := PointKey{SlaveID: 1, Area: "holding", Offset: 6, Name: "旧点位"}
	kNew := PointKey{SlaveID: 1, Area: "holding", Offset: 8, Name: "新点位"}

	left := store.Capture("左基准", SnapshotSourceManual, []SnapshotItem{
		{Key: kTemp, RawRegs: []uint16{0x00FA}, ScaledText: "25.0", NumericValue: 25.0, HasNumeric: true, Unit: "℃"},
		{Key: kPress, RawRegs: []uint16{0x0064}, ScaledText: "1.00", NumericValue: 1.0, HasNumeric: true, Unit: "MPa"},
		{Key: kValve, RawRegs: []uint16{0x0032}, ScaledText: "50", NumericValue: 50, HasNumeric: true, Unit: "%"},
		{Key: kOld, RawRegs: []uint16{0x0001}, ScaledText: "1"},
	}, t0)

	right := store.Capture("右对比", SnapshotSourceManual, []SnapshotItem{
		{Key: kTemp, RawRegs: []uint16{0x0113}, ScaledText: "27.5", NumericValue: 27.5, HasNumeric: true, Unit: "℃", PacketID: 201},
		{Key: kPress, RawRegs: []uint16{0x0064}, ScaledText: "1.00", NumericValue: 1.0, HasNumeric: true, Unit: "MPa", PacketID: 202},
		{Key: kValve, RawRegs: []uint16{0x0032}, ScaledText: "50", Quality: "timeout", PacketID: 203},
		{Key: kNew, RawRegs: []uint16{0x000A}, ScaledText: "10", PacketID: 204},
	}, t0.Add(5*time.Second))

	// Full diff
	allRows := DiffSnapshots(left, right, DiffOptions{OnlyChanged: false})
	if len(allRows) != 5 {
		t.Fatalf("expected 5 diff rows, got %d", len(allRows))
	}
	if allRows[0].Status != DiffModified || allRows[0].DeltaText != "+2.5 ℃" {
		t.Fatalf("unexpected temp diff: %+v", allRows[0])
	}
	if allRows[1].Status != DiffUnchanged {
		t.Fatalf("expected pressure unchanged, got %+v", allRows[1])
	}
	if allRows[2].Status != DiffFaulted || allRows[2].DeltaText != "质量异常: timeout" {
		t.Fatalf("expected valve faulted, got %+v", allRows[2])
	}
	if allRows[3].Status != DiffRemoved {
		t.Fatalf("expected old point removed, got %+v", allRows[3])
	}
	if allRows[4].Status != DiffAdded {
		t.Fatalf("expected new point added, got %+v", allRows[4])
	}

	// OnlyChanged + CompareHex
	hexRows := DiffSnapshots(left, right, DiffOptions{OnlyChanged: true, CompareHex: true})
	if len(hexRows) != 4 {
		t.Fatalf("expected 4 changed rows, got %d", len(hexRows))
	}
	if hexRows[0].DeltaText != "0x00FA -> 0x0113" {
		t.Fatalf("expected hex delta '0x00FA -> 0x0113', got %q", hexRows[0].DeltaText)
	}
}

func TestFormatSnapshotDiffCSV(t *testing.T) {
	left := PointSnapshot{
		ID: "snap-1",
		Items: map[PointKey]SnapshotItem{
			{SlaveID: 1, Area: "holding", Offset: 0, Name: "供温"}: {
				Key:     PointKey{SlaveID: 1, Area: "holding", Offset: 0, Name: "供温"},
				RawRegs: []uint16{0x00FA}, ScaledText: "25.0", NumericValue: 25.0, HasNumeric: true, Unit: "℃",
			},
		},
	}
	right := PointSnapshot{
		ID: "snap-2",
		Items: map[PointKey]SnapshotItem{
			{SlaveID: 1, Area: "holding", Offset: 0, Name: "供温"}: {
				Key:     PointKey{SlaveID: 1, Area: "holding", Offset: 0, Name: "供温"},
				RawRegs: []uint16{0x0104}, ScaledText: "26.0", NumericValue: 26.0, HasNumeric: true, Unit: "℃", PacketID: 888,
			},
		},
	}

	diffRows := DiffSnapshots(left, right, DiffOptions{OnlyChanged: true})
	csvBytes, err := FormatSnapshotDiffCSV(diffRows, false)
	if err != nil {
		t.Fatalf("FormatSnapshotDiffCSV failed: %v", err)
	}
	if !bytes.HasPrefix(csvBytes, []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatal("expected UTF-8 BOM prefix on diff CSV")
	}

	r := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(csvBytes, []byte{0xEF, 0xBB, 0xBF})))
	records, err := r.ReadAll()
	if err != nil {
		t.Fatalf("failed to parse diff CSV: %v", err)
	}
	if len(records) != 2 {
		t.Fatalf("expected header + 1 diff row, got %d", len(records))
	}
	if records[1][3] != "供温" || records[1][4] != string(DiffModified) || records[1][5] != "25.0" || records[1][6] != "26.0" || records[1][10] != "888" {
		t.Fatalf("unexpected diff CSV row: %+v", records[1])
	}
}

func TestSnapshotStoreDeleteBaselineAndImmutability(t *testing.T) {
	store := NewSnapshotStore(5)
	regs := []uint16{0x1234}
	snap := store.Capture("基线", SnapshotSourceManual, []SnapshotItem{
		{Key: PointKey{SlaveID: 1, Area: "holding", Offset: 1, Name: "A"}, RawRegs: regs, ScaledText: "4660"},
	}, time.Now())

	// Mutating caller slice must not affect stored snapshot
	regs[0] = 0xFFFF
	got, ok := store.Get(snap.ID)
	if !ok {
		t.Fatal("expected snapshot to exist")
	}
	item := got.Items[PointKey{SlaveID: 1, Area: "holding", Offset: 1, Name: "A"}]
	if fmt.Sprintf("0x%04X", item.RawRegs[0]) != "0x1234" {
		t.Fatalf("snapshot raw regs were mutated externally: %v", item.RawRegs)
	}

	if err := store.SetBaseline(snap.ID); err != nil {
		t.Fatalf("SetBaseline failed: %v", err)
	}
	if !store.Delete(snap.ID) {
		t.Fatal("expected Delete to return true")
	}
	if _, hasBase := store.Baseline(); hasBase {
		t.Fatal("deleting baseline snapshot must clear active baseline")
	}
}

func TestSparseFilterMatchesFullDiff(t *testing.T) {
	store := NewSnapshotStore(2)
	item := func(n uint16, q string) SnapshotItem {
		return SnapshotItem{Key: PointKey{Offset: n}, RawRegs: []uint16{42}, Quality: q}
	}
	left := store.Capture("left", "", []SnapshotItem{item(1, "ok"), item(2, "ok"), item(3, "timeout"), item(4, "ok")}, time.Now())
	right := store.Capture("right", "", []SnapshotItem{item(1, "ok"), item(2, "timeout"), item(3, "ok"), item(5, "ok")}, time.Now())
	for _, hex := range []bool{false, true} {
		rows := DiffSnapshots(left, right, DiffOptions{CompareHex: hex, OnlyChanged: true})
		if len(rows) != 4 {
			t.Fatalf("got %v", rows)
		}
		for i, status := range []DiffStatus{DiffFaulted, DiffModified, DiffRemoved, DiffAdded} {
			if rows[i].Key.Offset != uint16(i+2) || rows[i].Status != status {
				t.Fatalf("row %d: %+v", i, rows[i])
			}
		}
		rows[0].Right.RawRegs[0] = 0
		if right.Items[rows[0].Key].RawRegs[0] != 42 {
			t.Fatal("diff mutated snapshot")
		}
	}
}
