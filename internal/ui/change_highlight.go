package ui

import (
	"image/color"
	"sync"
	"time"

	"fyne.io/fyne/v2/canvas"

	"modbus-ai-studio/internal/diag"
)

const (
	// DefaultBatchFlushInterval enforces <= 4 FPS UI repaint throttling under high-frequency polling.
	DefaultBatchFlushInterval = 250 * time.Millisecond
)

// HighlightPalette defines theme-aware cell background colors for point change states.
type HighlightPalette struct {
	Up    color.NRGBA
	Down  color.NRGBA
	Flip  color.NRGBA
	Error color.NRGBA
}

// DefaultHighlightPalette returns a high-contrast soft palette calibrated for industrial GUIs.
// Alpha values stay within readable contrast bounds (<= 28% light, <= 35% dark) for legibility.
func DefaultHighlightPalette(darkTheme bool) HighlightPalette {
	if darkTheme {
		return HighlightPalette{
			Up:    color.NRGBA{R: 34, G: 197, B: 94, A: 76},
			Down:  color.NRGBA{R: 245, G: 158, B: 11, A: 82},
			Flip:  color.NRGBA{R: 56, G: 189, B: 248, A: 76},
			Error: color.NRGBA{R: 239, G: 68, B: 68, A: 88},
		}
	}
	return HighlightPalette{
		Up:    color.NRGBA{R: 22, G: 163, B: 74, A: 58},
		Down:  color.NRGBA{R: 217, G: 119, B: 6, A: 64},
		Flip:  color.NRGBA{R: 2, G: 132, B: 199, A: 58},
		Error: color.NRGBA{R: 220, G: 38, B: 38, A: 70},
	}
}

// HighlightFillColor computes the decayed RGBA tint for a given CellHighlightState.
func HighlightFillColor(state diag.CellHighlightState, palette HighlightPalette) color.NRGBA {
	if state.Intensity <= 0 {
		return color.NRGBA{}
	}
	var base color.NRGBA
	switch state.Direction {
	case diag.ChangeUp:
		base = palette.Up
	case diag.ChangeDown:
		base = palette.Down
	case diag.ChangeToggle:
		base = palette.Flip
	case diag.ChangeError:
		base = palette.Error
	default:
		return color.NRGBA{}
	}
	scale := float64(state.Intensity)
	if scale > 1 {
		scale = 1
	}
	alpha := uint8(float64(base.A) * scale)
	if alpha == 0 {
		return color.NRGBA{}
	}
	return color.NRGBA{R: base.R, G: base.G, B: base.B, A: alpha}
}

// ChangeHighlightAdapter bridges diag.ChangeTracker into Fyne UI state without spawning
// per-cell goroutines. Callers drive TickAt from a single shared 250ms ticker.
type ChangeHighlightAdapter struct {
	mu        sync.RWMutex
	tracker   *diag.ChangeTracker
	darkTheme bool
	active    map[diag.PointKey]diag.CellHighlightState
	onRepaint func([]diag.CellHighlightState)
}

// NewChangeHighlightAdapter constructs a thread-safe highlight adapter over diag.ChangeTracker.
func NewChangeHighlightAdapter(tracker *diag.ChangeTracker, darkTheme bool, onRepaint func([]diag.CellHighlightState)) *ChangeHighlightAdapter {
	if tracker == nil {
		tracker = diag.NewChangeTracker(diag.ChangeTrackerOptions{})
	}
	return &ChangeHighlightAdapter{
		tracker:   tracker,
		darkTheme: darkTheme,
		active:    make(map[diag.PointKey]diag.CellHighlightState),
		onRepaint: onRepaint,
	}
}

// Tracker returns the underlying pure-Go ChangeTracker.
func (a *ChangeHighlightAdapter) Tracker() *diag.ChangeTracker {
	return a.tracker
}

// ObserveSample forwards a polling sample to ChangeTracker.
func (a *ChangeHighlightAdapter) ObserveSample(sample diag.PointSample) (diag.CellHighlightState, bool) {
	return a.tracker.Observe(sample)
}

// SetDarkTheme switches the highlight palette between light and dark modes and notifies
// listeners only when active highlights exist so idle frames stay quiet.
func (a *ChangeHighlightAdapter) SetDarkTheme(dark bool) {
	a.mu.Lock()
	changed := a.darkTheme != dark
	a.darkTheme = dark
	hasActive := len(a.active) > 0
	cb := a.onRepaint
	states := make([]diag.CellHighlightState, 0, len(a.active))
	if changed && hasActive && cb != nil {
		for _, st := range a.active {
			states = append(states, st)
		}
	}
	a.mu.Unlock()

	if changed && hasActive && cb != nil {
		cb(states)
	}
}

// TickAt advances decay using a single caller-supplied timestamp and invokes onRepaint only when dirty.
func (a *ChangeHighlightAdapter) TickAt(now time.Time) ([]diag.CellHighlightState, bool) {
	states, dirty := a.tracker.Tick(now)
	next := make(map[diag.PointKey]diag.CellHighlightState, len(states))
	for _, st := range states {
		next[st.Key] = st
	}

	a.mu.Lock()
	a.active = next
	cb := a.onRepaint
	a.mu.Unlock()

	if dirty && cb != nil {
		cb(states)
	}
	return states, dirty
}

// ClearHighlights clears all active highlights and notifies the repaint callback.
func (a *ChangeHighlightAdapter) ClearHighlights() {
	a.tracker.ClearHighlights()
	a.mu.Lock()
	a.active = make(map[diag.PointKey]diag.CellHighlightState)
	cb := a.onRepaint
	a.mu.Unlock()
	if cb != nil {
		cb(nil)
	}
}

// HasActiveHighlights reports whether any point currently has an active highlight.
func (a *ChangeHighlightAdapter) HasActiveHighlights() bool {
	return a.tracker.HasActiveHighlights()
}

// FillForKey returns the current cell tint color for key.
func (a *ChangeHighlightAdapter) FillForKey(key diag.PointKey) color.NRGBA {
	a.mu.RLock()
	st, ok := a.active[key]
	palette := DefaultHighlightPalette(a.darkTheme)
	a.mu.RUnlock()
	if !ok {
		return color.NRGBA{}
	}
	return HighlightFillColor(st, palette)
}

// ApplyCellHighlight paints a canvas rectangle behind a table cell for visual feedback.
func ApplyCellHighlight(bg *canvas.Rectangle, state diag.CellHighlightState, darkTheme bool) {
	if bg == nil {
		return
	}
	fill := HighlightFillColor(state, DefaultHighlightPalette(darkTheme))
	bg.FillColor = fill
	if fill.A == 0 {
		bg.Hide()
	} else {
		bg.Show()
	}
	bg.Refresh()
}
