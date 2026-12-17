package diag

import (
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// ChangeDirection classifies how a point value changed between polling cycles.
type ChangeDirection uint8

const (
	ChangeNone ChangeDirection = iota
	ChangeUp
	ChangeDown
	ChangeToggle // BOOL or non-numeric state change
	ChangeError  // Communication failure or decode error
)

// String returns a human-readable Chinese label for UI and diagnostic output.
func (d ChangeDirection) String() string {
	switch d {
	case ChangeUp:
		return "上升"
	case ChangeDown:
		return "下降"
	case ChangeToggle:
		return "翻转"
	case ChangeError:
		return "异常"
	default:
		return "无变化"
	}
}

// PointKey uniquely identifies a point or register slot inside a workspace.
type PointKey struct {
	SlaveID uint8
	Area    string // coil / discrete / holding / input
	Offset  uint16
	Name    string
}

func normalizePointKey(k PointKey) PointKey {
	k.Area = strings.ToLower(strings.TrimSpace(k.Area))
	k.Name = strings.TrimSpace(k.Name)
	return k
}

func comparePointKeys(a, b PointKey) int {
	if a.SlaveID != b.SlaveID {
		if a.SlaveID < b.SlaveID {
			return -1
		}
		return 1
	}
	if a.Area != b.Area {
		if a.Area < b.Area {
			return -1
		}
		return 1
	}
	if a.Offset != b.Offset {
		if a.Offset < b.Offset {
			return -1
		}
		return 1
	}
	if a.Name < b.Name {
		return -1
	}
	if a.Name > b.Name {
		return 1
	}
	return 0
}

// PointSample represents one observed reading of a point from a polling cycle.
type PointSample struct {
	Key          PointKey
	RawRegs      []uint16
	ScaledText   string
	NumericValue float64
	HasNumeric   bool
	BoolValue    bool
	HasBool      bool
	Quality      string // "" or "ok" means healthy; any other value indicates an error
	PacketID     int64
	ObservedAt   time.Time
}

// CellHighlightState describes the current highlight state of a point cell.
// It holds no GUI objects so the core package stays decoupled from Fyne.
type CellHighlightState struct {
	Key        PointKey
	Direction  ChangeDirection
	ChangedAt  time.Time
	Intensity  float32 // 1.0 -> 0.0 linear decay; ChangeError stays 1.0 until recovery
	PrevRaw    []uint16
	CurrRaw    []uint16
	PrevScaled string
	CurrScaled string
	PacketID   int64
}

func cloneHighlight(s CellHighlightState) CellHighlightState {
	s.PrevRaw = slices.Clone(s.PrevRaw)
	s.CurrRaw = slices.Clone(s.CurrRaw)
	return s
}

// ChangeTrackerOptions configures highlight decay and bounded change history.
type ChangeTrackerOptions struct {
	DecayDuration time.Duration // Default: 3s
	Persistent    bool          // Keep non-error highlights at 1.0 until ClearHighlights
	HistoryLimit  int           // Default: 500
}

const (
	defaultDecayDuration = 3 * time.Second
	defaultHistoryLimit  = 500
)

type observedPoint struct {
	raw        []uint16
	scaled     string
	numVal     float64
	hasNum     bool
	boolVal    bool
	hasBool    bool
	quality    string
	packetID   int64
	observedAt time.Time
}

// ChangeTracker tracks live value changes, drives zero-goroutine highlight decay via Tick,
// and retains a bounded ring buffer of recent changes for diagnostic inspection.
type ChangeTracker struct {
	mu            sync.RWMutex
	decayDuration time.Duration
	persistent    bool
	historyLimit  int

	latest map[PointKey]observedPoint
	active map[PointKey]CellHighlightState
	dirty  bool

	history      []CellHighlightState
	historyHead  int
	historyCount int
}

// NewChangeTracker creates a thread-safe ChangeTracker with sensible defaults.
func NewChangeTracker(opts ChangeTrackerOptions) *ChangeTracker {
	decay := opts.DecayDuration
	if decay <= 0 {
		decay = defaultDecayDuration
	}
	limit := opts.HistoryLimit
	if limit <= 0 {
		limit = defaultHistoryLimit
	}
	return &ChangeTracker{
		decayDuration: decay,
		persistent:    opts.Persistent,
		historyLimit:  limit,
		latest:        make(map[PointKey]observedPoint),
		active:        make(map[PointKey]CellHighlightState),
		history:       make([]CellHighlightState, limit),
	}
}

func isQualityOK(q string) bool {
	q = strings.ToLower(strings.TrimSpace(q))
	return q == "" || q == "ok"
}

// Observe records a new polling sample. It returns the resulting highlight state and whether
// a change or error transition occurred. Initial healthy samples establish a baseline without highlighting.
func (t *ChangeTracker) Observe(sample PointSample) (CellHighlightState, bool) {
	key := normalizePointKey(sample.Key)
	now := sample.ObservedAt
	if now.IsZero() {
		now = time.Now()
	}
	curr := observedPoint{
		raw:        slices.Clone(sample.RawRegs),
		scaled:     sample.ScaledText,
		numVal:     sample.NumericValue,
		hasNum:     sample.HasNumeric,
		boolVal:    sample.BoolValue,
		hasBool:    sample.HasBool,
		quality:    strings.TrimSpace(sample.Quality),
		packetID:   sample.PacketID,
		observedAt: now,
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	prev, exists := t.latest[key]
	currOK := isQualityOK(curr.quality)

	if !currOK {
		// Record error highlight (persistent until recovery).
		state := CellHighlightState{
			Key:        key,
			Direction:  ChangeError,
			ChangedAt:  now,
			Intensity:  1.0,
			PrevRaw:    slices.Clone(prev.raw),
			CurrRaw:    slices.Clone(curr.raw),
			PrevScaled: prev.scaled,
			CurrScaled: curr.scaled,
			PacketID:   curr.packetID,
		}
		wasError := exists && !isQualityOK(prev.quality)
		t.latest[key] = curr
		t.active[key] = state
		t.dirty = true
		if !wasError || prev.quality != curr.quality || prev.scaled != curr.scaled {
			t.appendHistoryLocked(state)
		}
		return cloneHighlight(state), true
	}

	// First healthy reading establishes baseline with no highlight.
	if !exists {
		t.latest[key] = curr
		return CellHighlightState{}, false
	}

	prevOK := isQualityOK(prev.quality)
	if !prevOK {
		// Recovered from error: clear the error highlight and update baseline.
		delete(t.active, key)
		t.latest[key] = curr
		t.dirty = true
		return CellHighlightState{}, true
	}

	dir := classifyChange(prev, curr)
	t.latest[key] = curr
	if dir == ChangeNone {
		return CellHighlightState{}, false
	}

	state := CellHighlightState{
		Key:        key,
		Direction:  dir,
		ChangedAt:  now,
		Intensity:  1.0,
		PrevRaw:    slices.Clone(prev.raw),
		CurrRaw:    slices.Clone(curr.raw),
		PrevScaled: prev.scaled,
		CurrScaled: curr.scaled,
		PacketID:   curr.packetID,
	}
	t.active[key] = state
	t.dirty = true
	t.appendHistoryLocked(state)
	return cloneHighlight(state), true
}

func classifyChange(prev, curr observedPoint) ChangeDirection {
	if prev.hasBool && curr.hasBool {
		if prev.boolVal != curr.boolVal {
			return ChangeToggle
		}
		return ChangeNone
	}
	if prev.hasNum && curr.hasNum {
		if curr.numVal > prev.numVal {
			return ChangeUp
		}
		if curr.numVal < prev.numVal {
			return ChangeDown
		}
		return ChangeNone
	}
	if !slices.Equal(prev.raw, curr.raw) {
		if len(prev.raw) == 1 && len(curr.raw) == 1 {
			if curr.raw[0] > prev.raw[0] {
				return ChangeUp
			}
			return ChangeDown
		}
		return ChangeToggle
	}
	if prev.scaled != curr.scaled {
		return ChangeToggle
	}
	return ChangeNone
}

// Tick advances highlight decay using a single caller-supplied timestamp (e.g., 250ms UI ticker).
// It returns a deterministically sorted slice of currently active highlights and whether the UI should repaint.
func (t *ChangeTracker) Tick(now time.Time) ([]CellHighlightState, bool) {
	if now.IsZero() {
		now = time.Now()
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	changed := t.dirty
	t.dirty = false

	for key, state := range t.active {
		if state.Direction == ChangeError || t.persistent {
			if state.Intensity != 1.0 {
				state.Intensity = 1.0
				t.active[key] = state
				changed = true
			}
			continue
		}

		elapsed := now.Sub(state.ChangedAt)
		if elapsed < 0 {
			elapsed = 0
		}
		if elapsed >= t.decayDuration {
			delete(t.active, key)
			changed = true
			continue
		}

		nextIntensity := 1.0 - float32(elapsed)/float32(t.decayDuration)
		if nextIntensity < 0 {
			nextIntensity = 0
		}
		if nextIntensity != state.Intensity {
			state.Intensity = nextIntensity
			t.active[key] = state
			changed = true
		}
	}

	out := make([]CellHighlightState, 0, len(t.active))
	for _, state := range t.active {
		out = append(out, cloneHighlight(state))
	}
	sort.Slice(out, func(i, j int) bool {
		return comparePointKeys(out[i].Key, out[j].Key) < 0
	})
	return out, changed
}

// HasActiveHighlights reports whether any cell currently has an active highlight.
// Callers can pause the shared 250ms UI ticker when this returns false.
func (t *ChangeTracker) HasActiveHighlights() bool {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return len(t.active) > 0
}

// ClearHighlights clears all active highlights (including errors) and marks the tracker dirty.
func (t *ChangeTracker) ClearHighlights() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.active) > 0 {
		clear(t.active)
		t.dirty = true
	}
}

// RecentChanges returns up to limit recent changes in newest-first order.
// If limit <= 0, all retained changes (up to HistoryLimit) are returned.
func (t *ChangeTracker) RecentChanges(limit int) []CellHighlightState {
	t.mu.RLock()
	defer t.mu.RUnlock()

	if t.historyCount == 0 {
		return nil
	}
	n := t.historyCount
	if limit > 0 && limit < n {
		n = limit
	}
	out := make([]CellHighlightState, 0, n)
	for i := 0; i < n; i++ {
		idx := (t.historyHead - 1 - i + t.historyLimit) % t.historyLimit
		out = append(out, cloneHighlight(t.history[idx]))
	}
	return out
}

// RecentChangesFor returns up to limit recent changes matching key in newest-first order.
func (t *ChangeTracker) RecentChangesFor(key PointKey, limit int) []CellHighlightState {
	key = normalizePointKey(key)
	t.mu.RLock()
	defer t.mu.RUnlock()

	if t.historyCount == 0 {
		return nil
	}
	var out []CellHighlightState
	for i := 0; i < t.historyCount; i++ {
		idx := (t.historyHead - 1 - i + t.historyLimit) % t.historyLimit
		item := t.history[idx]
		if item.Key == key {
			out = append(out, cloneHighlight(item))
			if limit > 0 && len(out) >= limit {
				break
			}
		}
	}
	return out
}

func (t *ChangeTracker) appendHistoryLocked(state CellHighlightState) {
	t.history[t.historyHead] = cloneHighlight(state)
	t.historyHead = (t.historyHead + 1) % t.historyLimit
	if t.historyCount < t.historyLimit {
		t.historyCount++
	}
}
