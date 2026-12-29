package regsearch

import (
	"context"
	"testing"

	"modbus-ai-studio/internal/modbus"
)

func fullPointFixture() (*fakeClient, SearchSpec) {
	regs := make(map[uint16]uint16, 65536)
	for i := 0; i < 65536; i++ {
		regs[uint16(i)] = uint16(i)
	}
	area := modbus.AreaHoldingRegisters
	return &fakeClient{slaves: map[byte]*fakeSlave{1: {regs: map[modbus.Area]map[uint16]uint16{area: regs}}}},
		SearchSpec{Slaves: []byte{1}, Areas: []modbus.Area{area}, Mode: ModeFull, Strategy: StrategyExact}
}

func BenchmarkFullPoints(b *testing.B) {
	c, spec := fullPointFixture()
	ctx := context.Background()
	snap, err := Scan(ctx, c, spec, nil)
	if err != nil {
		b.Fatal(err)
	}
	b.Run("Scan", func(b *testing.B) {
		for b.Loop() {
			if _, err := Scan(ctx, c, spec, nil); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("List", func(b *testing.B) {
		for b.Loop() {
			v := FilterSnapshot(snap, FilterSpec{Usable: true})
			SortFilterView(&v, "addr", false)
		}
	})
	b.Run("Search", func(b *testing.B) {
		for b.Loop() {
			_ = FilterSnapshot(snap, FilterSpec{Usable: true, Text: "65535"})
		}
	})
	b.Run("Refine", func(b *testing.B) {
		for b.Loop() {
			if _, err := Refine(ctx, c, snap, RefineSpec{Delta: DeltaChanged}, nil); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func TestFullPointsLastAddressAndGap(t *testing.T) {
	c, spec := fullPointFixture()
	regs := c.slaves[1].regs[spec.Areas[0]]
	delete(regs, 32768)
	snap, err := Scan(context.Background(), c, spec, nil)
	if err != nil || len(snap.Entries) != 65535 || snap.Summary.Requests > 580 {
		t.Fatalf("full scan: %v %+v", err, snap.Summary)
	}
	view := FilterSnapshot(snap, FilterSpec{Usable: true})
	if len(view.Candidates) != 0 || len(view.Entries) != 65535 || view.Entries[65534].Offset != 65535 {
		t.Fatal("raw view must include last address")
	}
	regs[65535] = 0
	regs[0] = 1
	delete(regs, 37000)
	c.onReq = func(r modbus.Request) {
		if r.Address <= 32768 && int(r.Address)+int(r.Quantity) > 32768 {
			t.Fatal("reread crossed known hole")
		}
	}
	got, err := Refine(context.Background(), c, snap, RefineSpec{Delta: DeltaChanged}, nil)
	if err != nil || len(got.Entries) != 2 || got.Entries[1].Offset != 65535 || got.Summary.Requests > 570 {
		t.Fatalf("gap search: %v %+v", err, got.Summary)
	}
}

func TestResumeInsideFailedBatch(t *testing.T) {
	c, spec := fullPointFixture()
	spec.Mode = ModeSegmented
	spec.Ranges = []AddrRange{{Start: 0, Count: 120}}
	delete(c.slaves[1].regs[spec.Areas[0]], 90)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c.onReq = func(r modbus.Request) {
		if r.Address == 60 {
			cancel()
		}
	}
	partial, err := Scan(ctx, c, spec, nil)
	if err != nil || !CanResume(partial) || partial.Cursor.NextOffset != 60 {
		t.Fatalf("cursor %v err %v", partial.Cursor, err)
	}
	c.onReq = func(r modbus.Request) {
		if r.Address < 60 {
			t.Fatalf("re-read finished address %d", r.Address)
		}
	}
	got, err := Resume(context.Background(), c, partial, 0, nil)
	if err != nil || len(got.Entries) != 119 || !got.Cursor.Complete {
		t.Fatalf("resume: %v %+v", err, got.Summary)
	}
}

func TestFeedbackWaitCancelAndTimeout(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if WaitForFeedback(ctx, 60000) {
		t.Fatal("wait ignored cancellation")
	}
	c, spec := fullPointFixture()
	spec.Mode = ModeSegmented
	spec.Ranges = []AddrRange{{Start: 0, Count: 120}}
	snap, err := Scan(context.Background(), c, spec, nil)
	if err != nil {
		t.Fatal(err)
	}
	c.slaves[1].timeoutAll = true
	before := c.requests
	if _, err := Refine(context.Background(), c, snap, RefineSpec{Delta: DeltaChanged}, nil); err == nil || c.requests != before+1 {
		t.Fatal("timeout must abort without single-address retries")
	}
}
