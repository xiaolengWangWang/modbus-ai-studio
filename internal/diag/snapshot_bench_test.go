package diag

import (
	"testing"
	"time"
)

func BenchmarkSparseSnapshot(b *testing.B) {
	items := make([]SnapshotItem, 2000)
	for i := range items {
		items[i] = SnapshotItem{Key: PointKey{SlaveID: 1, Area: "coil", Offset: uint16(i)}, RawRegs: []uint16{0}}
	}
	store := NewSnapshotStore(2)
	base := store.Capture("base", "", items, time.Now())
	items[100].RawRegs[0] = 1
	next := store.Capture("next", "", items, time.Now())
	for b.Loop() {
		if len(DiffSnapshots(base, next, DiffOptions{OnlyChanged: true, CompareHex: true})) != 1 {
			b.Fatal("unexpected diff")
		}
	}
}
