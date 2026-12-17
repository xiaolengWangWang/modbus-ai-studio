package diag

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestChangeTrackerDirectionAndDecayLifecycle(t *testing.T) {
	t0 := time.Date(2026, 12, 17, 14, 0, 0, 0, time.UTC)
	tracker := NewChangeTracker(ChangeTrackerOptions{
		DecayDuration: 3 * time.Second,
		HistoryLimit:  10,
	})

	tempKey := PointKey{SlaveID: 1, Area: "holding", Offset: 0, Name: "一网供温"}
	coilKey := PointKey{SlaveID: 1, Area: "coil", Offset: 2, Name: "循环泵启停"}

	// First healthy sample sets baseline without highlight.
	if _, changed := tracker.Observe(PointSample{
		Key:          tempKey,
		RawRegs:      []uint16{0x00FA},
		ScaledText:   "25.0",
		NumericValue: 25.0,
		HasNumeric:   true,
		ObservedAt:   t0,
	}); changed {
		t.Fatal("initial healthy sample must not trigger a highlight")
	}
	if tracker.HasActiveHighlights() {
		t.Fatal("expected no active highlights after initial baseline")
	}

	// Numeric increase -> ChangeUp
	st, changed := tracker.Observe(PointSample{
		Key:          tempKey,
		RawRegs:      []uint16{0x0104},
		ScaledText:   "26.0",
		NumericValue: 26.0,
		HasNumeric:   true,
		PacketID:     101,
		ObservedAt:   t0.Add(200 * time.Millisecond),
	})
	if !changed || st.Direction != ChangeUp || st.Intensity != 1.0 || st.PacketID != 101 {
		t.Fatalf("expected ChangeUp highlight with intensity 1.0, got changed=%v state=%+v", changed, st)
	}

	// Halfway through 3s decay -> intensity ~0.5
	active, dirty := tracker.Tick(t0.Add(1700 * time.Millisecond))
	if !dirty || len(active) != 1 {
		t.Fatalf("expected 1 active highlight and dirty=true, got dirty=%v len=%d", dirty, len(active))
	}
	if active[0].Intensity < 0.45 || active[0].Intensity > 0.55 {
		t.Fatalf("expected ~0.5 intensity halfway through decay, got %f", active[0].Intensity)
	}

	// After 3s decay -> expired and removed
	active, dirty = tracker.Tick(t0.Add(3200 * time.Millisecond))
	if !dirty || len(active) != 0 || tracker.HasActiveHighlights() {
		t.Fatalf("expected expired highlight to be pruned, got dirty=%v len=%d", dirty, len(active))
	}

	// Idle tick reports dirty=false
	if _, dirty = tracker.Tick(t0.Add(3500 * time.Millisecond)); dirty {
		t.Fatal("expected idle tick with no active highlights to report dirty=false")
	}

	// Numeric decrease -> ChangeDown
	st, changed = tracker.Observe(PointSample{
		Key:          tempKey,
		RawRegs:      []uint16{0x00F0},
		ScaledText:   "24.0",
		NumericValue: 24.0,
		HasNumeric:   true,
		PacketID:     102,
		ObservedAt:   t0.Add(4 * time.Second),
	})
	if !changed || st.Direction != ChangeDown || st.PrevScaled != "26.0" || st.CurrScaled != "24.0" {
		t.Fatalf("expected ChangeDown from 26.0 to 24.0, got changed=%v state=%+v", changed, st)
	}

	// Bool baseline + toggle -> ChangeToggle
	tracker.Observe(PointSample{Key: coilKey, BoolValue: false, HasBool: true, ScaledText: "0", ObservedAt: t0})
	st, changed = tracker.Observe(PointSample{Key: coilKey, BoolValue: true, HasBool: true, ScaledText: "1", ObservedAt: t0.Add(5 * time.Second)})
	if !changed || st.Direction != ChangeToggle {
		t.Fatalf("expected ChangeToggle for bool flip, got changed=%v state=%+v", changed, st)
	}
}

func TestChangeTrackerErrorPersistsUntilRecovery(t *testing.T) {
	t0 := time.Date(2026, 12, 17, 14, 10, 0, 0, time.UTC)
	tracker := NewChangeTracker(ChangeTrackerOptions{DecayDuration: 2 * time.Second})
	key := PointKey{SlaveID: 2, Area: "input", Offset: 10, Name: "补水压力"}

	tracker.Observe(PointSample{Key: key, NumericValue: 1.2, HasNumeric: true, ScaledText: "1.2", ObservedAt: t0})

	st, changed := tracker.Observe(PointSample{
		Key:        key,
		Quality:    "timeout",
		ScaledText: "1.2",
		PacketID:   55,
		ObservedAt: t0.Add(time.Second),
	})
	if !changed || st.Direction != ChangeError {
		t.Fatalf("expected ChangeError, got changed=%v state=%+v", changed, st)
	}

	// Error highlight must NOT decay even well past DecayDuration
	active, _ := tracker.Tick(t0.Add(30 * time.Second))
	if len(active) != 1 || active[0].Direction != ChangeError || active[0].Intensity != 1.0 {
		t.Fatalf("error highlight must remain persistent at intensity 1.0, got %+v", active)
	}

	// Recovery clears the error highlight
	_, recovered := tracker.Observe(PointSample{
		Key:          key,
		NumericValue: 1.2,
		HasNumeric:   true,
		ScaledText:   "1.2",
		Quality:      "ok",
		ObservedAt:   t0.Add(31 * time.Second),
	})
	if !recovered || tracker.HasActiveHighlights() {
		t.Fatal("healthy reading after error must clear error highlight")
	}
}

func TestChangeTrackerBoundedRingBufferAndPerPointFilter(t *testing.T) {
	t0 := time.Date(2026, 12, 17, 14, 20, 0, 0, time.UTC)
	tracker := NewChangeTracker(ChangeTrackerOptions{HistoryLimit: 5})
	k1 := PointKey{SlaveID: 1, Area: "holding", Offset: 0, Name: "P1"}
	k2 := PointKey{SlaveID: 1, Area: "holding", Offset: 1, Name: "P2"}

	tracker.Observe(PointSample{Key: k1, NumericValue: 0, HasNumeric: true, ObservedAt: t0})
	tracker.Observe(PointSample{Key: k2, NumericValue: 0, HasNumeric: true, ObservedAt: t0})

	for i := 1; i <= 8; i++ {
		tracker.Observe(PointSample{
			Key:          k1,
			NumericValue: float64(i),
			HasNumeric:   true,
			ScaledText:   fmt.Sprintf("%d", i),
			PacketID:     int64(i),
			ObservedAt:   t0.Add(time.Duration(i) * time.Second),
		})
	}
	tracker.Observe(PointSample{
		Key:          k2,
		NumericValue: 99,
		HasNumeric:   true,
		ScaledText:   "99",
		PacketID:     99,
		ObservedAt:   t0.Add(9 * time.Second),
	})

	recent := tracker.RecentChanges(0)
	if len(recent) != 5 {
		t.Fatalf("expected ring buffer capped at 5, got %d", len(recent))
	}
	if recent[0].Key != k2 || recent[0].CurrScaled != "99" {
		t.Fatalf("expected newest change to be P2=99, got %+v", recent[0])
	}
	if recent[4].Key != k1 || recent[4].CurrScaled != "5" {
		t.Fatalf("expected oldest retained change to be P1=5, got %+v", recent[4])
	}

	k1History := tracker.RecentChangesFor(k1, 2)
	if len(k1History) != 2 || k1History[0].CurrScaled != "8" || k1History[1].CurrScaled != "7" {
		t.Fatalf("unexpected per-point history for P1: %+v", k1History)
	}
}

func TestChangeTrackerConcurrentSafety(t *testing.T) {
	tracker := NewChangeTracker(ChangeTrackerOptions{DecayDuration: time.Second, HistoryLimit: 100})
	key := PointKey{SlaveID: 1, Area: "holding", Offset: 0, Name: "Freq"}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		now := time.Now()
		for i := 0; i < 200; i++ {
			tracker.Observe(PointSample{
				Key:          key,
				RawRegs:      []uint16{uint16(i)},
				NumericValue: float64(i),
				HasNumeric:   true,
				ScaledText:   fmt.Sprintf("%d", i),
				ObservedAt:   now.Add(time.Duration(i) * time.Millisecond),
			})
		}
	}()
	go func() {
		defer wg.Done()
		now := time.Now()
		for i := 0; i < 200; i++ {
			tracker.Tick(now.Add(time.Duration(i*5) * time.Millisecond))
			_ = tracker.RecentChanges(10)
			_ = tracker.HasActiveHighlights()
		}
	}()
	wg.Wait()

	tracker.ClearHighlights()
	if tracker.HasActiveHighlights() {
		t.Fatal("expected no active highlights after ClearHighlights")
	}
}
