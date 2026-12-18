package ui

import (
	"fmt"
	"image/color"
	"strings"
	"sync"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/widget"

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
func DefaultHighlightPalette(darkTheme bool) HighlightPalette {
	if darkTheme {
		return HighlightPalette{
			Up:    color.NRGBA{R: 34, G: 197, B: 94, A: 76},
			Down:  color.NRGBA{R: 245, G: 158, B: 11, A: 82},
			Flip:  color.NRGBA{R: 56, G: 189, B: 248, A: 76},
			Error: color.NRGBA{R: 239, G: 68, B: 68, A: 92},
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

// SetDarkTheme switches the highlight palette between light and dark modes.
func (a *ChangeHighlightAdapter) SetDarkTheme(dark bool) {
	a.mu.Lock()
	a.darkTheme = dark
	a.mu.Unlock()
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

// SnapshotDiffPanel provides a non-modal Fyne panel for P0 snapshot capture, baseline pinning,
// diff filtering (OnlyChanged / Hex), and UTF-8 BOM CSV export.
type SnapshotDiffPanel struct {
	root       fyne.CanvasObject
	store      *diag.SnapshotStore
	labelEntry *widget.Entry
	leftSel    *widget.Select
	rightSel   *widget.Select
	onlyChgChk *widget.Check
	hexChk     *widget.Check
	statusLbl  *widget.Label
	summaryLbl *widget.Label
	exportBtn  *widget.Button
	list       *widget.List

	snapshots   []diag.PointSnapshot
	rows        []diag.SnapshotDiffRow
	syncing     bool
	onCapture   func(label string) diag.PointSnapshot
	onInspect   func(diag.SnapshotDiffRow)
	onExportCSV func([]byte)
}

// NewSnapshotDiffPanel constructs a reusable Fyne snapshot comparison panel.
func NewSnapshotDiffPanel(
	store *diag.SnapshotStore,
	onCapture func(label string) diag.PointSnapshot,
	onInspect func(diag.SnapshotDiffRow),
	onExportCSV func([]byte),
) *SnapshotDiffPanel {
	if store == nil {
		store = diag.NewSnapshotStore(20)
	}
	p := &SnapshotDiffPanel{
		store:       store,
		onCapture:   onCapture,
		onInspect:   onInspect,
		onExportCSV: onExportCSV,
	}

	p.labelEntry = widget.NewEntry()
	p.labelEntry.SetPlaceHolder("快照备注（可选）")

	captureBtn := widget.NewButton("拍快照", func() {
		label := strings.TrimSpace(p.labelEntry.Text)
		if p.onCapture != nil {
			snap := p.onCapture(label)
			if snap.ID != "" {
				p.RefreshSnapshots(snap.ID)
				return
			}
		}
		snap := p.store.Capture(label, diag.SnapshotSourceManual, nil, time.Now())
		p.RefreshSnapshots(snap.ID)
	})
	captureBtn.Importance = widget.HighImportance

	pinBtn := widget.NewButton("设为基准", func() {
		rightSnap, ok := p.selectedSnapshot(p.rightSel)
		if !ok {
			rightSnap, ok = p.selectedSnapshot(p.leftSel)
		}
		if !ok {
			return
		}
		if err := p.store.SetBaseline(rightSnap.ID); err == nil {
			p.statusLbl.SetText("已锁定基准：" + rightSnap.Label)
			p.RefreshSnapshots(rightSnap.ID)
		}
	})

	p.leftSel = widget.NewSelect(nil, func(string) {
		if !p.syncing {
			p.RecomputeDiff()
		}
	})
	p.rightSel = widget.NewSelect(nil, func(string) {
		if !p.syncing {
			p.RecomputeDiff()
		}
	})

	p.onlyChgChk = widget.NewCheck("仅看变化", func(bool) {
		if !p.syncing {
			p.RecomputeDiff()
		}
	})
	p.onlyChgChk.SetChecked(true)

	p.hexChk = widget.NewCheck("原始 Hex", func(bool) {
		if !p.syncing {
			p.RecomputeDiff()
		}
	})

	p.exportBtn = widget.NewButton("导出 Diff (CSV)", func() {
		data, err := p.ExportDiffCSV()
		if err != nil || len(data) == 0 {
			return
		}
		if p.onExportCSV != nil {
			p.onExportCSV(data)
		}
	})
	p.exportBtn.Disable()

	p.statusLbl = widget.NewLabel("基准：未设置 · 快照数：0")
	p.statusLbl.Wrapping = fyne.TextWrapWord

	p.summaryLbl = widget.NewLabel("暂无差异对比结果")
	p.summaryLbl.Wrapping = fyne.TextWrapWord

	p.list = widget.NewList(
		func() int { return len(p.rows) },
		func() fyne.CanvasObject {
			lbl := widget.NewLabel("")
			lbl.Wrapping = fyne.TextWrapWord
			return lbl
		},
		func(id widget.ListItemID, obj fyne.CanvasObject) {
			if id < 0 || id >= len(p.rows) {
				return
			}
			obj.(*widget.Label).SetText(formatSnapshotDiffRow(p.rows[id], p.hexChk.Checked))
		},
	)
	p.list.OnSelected = func(id widget.ListItemID) {
		if id < 0 || id >= len(p.rows) || p.onInspect == nil {
			return
		}
		p.onInspect(p.rows[id])
	}

	toolbar := container.New(flowLayout{},
		fixed(160, p.labelEntry),
		captureBtn,
		pinBtn,
		widget.NewLabel("基准"),
		fixed(160, p.leftSel),
		widget.NewLabel("对比"),
		fixed(160, p.rightSel),
		p.onlyChgChk,
		p.hexChk,
		p.exportBtn,
	)

	header := container.NewVBox(
		toolbar,
		p.statusLbl,
		p.summaryLbl,
		widget.NewSeparator(),
	)
	p.root = container.NewBorder(header, nil, nil, nil, p.list)
	p.RefreshSnapshots("")
	return p
}

// Object returns the root Fyne canvas object for embedding in the bottom dock tab.
func (p *SnapshotDiffPanel) Object() fyne.CanvasObject {
	return p.root
}

// RefreshSnapshots reloads retained snapshots from SnapshotStore and recomputes diff rows.
func (p *SnapshotDiffPanel) RefreshSnapshots(preferredRightID string) {
	p.snapshots = p.store.List()
	labels := make([]string, 0, len(p.snapshots))
	for _, s := range p.snapshots {
		labels = append(labels, snapshotOptionLabel(s))
	}

	p.syncing = true
	p.leftSel.Options = labels
	p.rightSel.Options = labels

	base, hasBase := p.store.Baseline()
	if len(p.snapshots) == 0 {
		p.leftSel.ClearSelected()
		p.rightSel.ClearSelected()
		p.statusLbl.SetText("基准：未设置 · 快照数：0")
	} else {
		leftIdx := 0
		if hasBase {
			for i, s := range p.snapshots {
				if s.ID == base.ID {
					leftIdx = i
					break
				}
			}
		} else if len(p.snapshots) > 1 {
			leftIdx = len(p.snapshots) - 1
		}

		rightIdx := 0
		if preferredRightID != "" {
			for i, s := range p.snapshots {
				if s.ID == preferredRightID {
					rightIdx = i
					break
				}
			}
		}

		p.leftSel.SetSelected(labels[leftIdx])
		p.rightSel.SetSelected(labels[rightIdx])
		baseDesc := "未设置"
		if hasBase {
			baseDesc = base.Label + "（已锁定）"
		}
		p.statusLbl.SetText(fmt.Sprintf("基准：%s · 快照数：%d", baseDesc, len(p.snapshots)))
	}
	p.syncing = false
	p.RecomputeDiff()
}

// RecomputeDiff recalculates diff rows between the currently selected left and right snapshots.
func (p *SnapshotDiffPanel) RecomputeDiff() {
	left, hasL := p.selectedSnapshot(p.leftSel)
	right, hasR := p.selectedSnapshot(p.rightSel)
	if !hasL || !hasR {
		p.rows = nil
		p.summaryLbl.SetText("请至少保留 1 份快照以生成对比")
		p.exportBtn.Disable()
		p.list.Refresh()
		return
	}

	opts := diag.DiffOptions{
		OnlyChanged: p.onlyChgChk.Checked,
		CompareHex:  p.hexChk.Checked,
	}
	p.rows = diag.DiffSnapshots(left, right, opts)

	var modCount, addCount, remCount, errCount int
	for _, r := range p.rows {
		switch r.Status {
		case diag.DiffModified:
			modCount++
		case diag.DiffAdded:
			addCount++
		case diag.DiffRemoved:
			remCount++
		case diag.DiffFaulted:
			errCount++
		}
	}

	p.summaryLbl.SetText(fmt.Sprintf("对比 %s vs %s：变更 %d · 新增 %d · 移除 %d · 异常 %d（共 %d 行）",
		left.Label, right.Label, modCount, addCount, remCount, errCount, len(p.rows)))
	if len(p.rows) == 0 {
		p.exportBtn.Disable()
	} else {
		p.exportBtn.Enable()
	}
	p.list.Refresh()
}

// Rows returns a copy of the currently displayed diff rows.
func (p *SnapshotDiffPanel) Rows() []diag.SnapshotDiffRow {
	return append([]diag.SnapshotDiffRow(nil), p.rows...)
}

// ExportDiffCSV renders the currently displayed diff rows into UTF-8 BOM CSV bytes.
func (p *SnapshotDiffPanel) ExportDiffCSV() ([]byte, error) {
	if len(p.rows) == 0 {
		return nil, nil
	}
	return diag.FormatSnapshotDiffCSV(p.rows, p.hexChk.Checked)
}

func (p *SnapshotDiffPanel) selectedSnapshot(sel *widget.Select) (diag.PointSnapshot, bool) {
	if sel == nil || sel.Selected == "" {
		return diag.PointSnapshot{}, false
	}
	for _, s := range p.snapshots {
		if snapshotOptionLabel(s) == sel.Selected {
			return s, true
		}
	}
	return diag.PointSnapshot{}, false
}

func snapshotOptionLabel(s diag.PointSnapshot) string {
	prefix := ""
	if s.Pinned {
		prefix = "[基准] "
	}
	return fmt.Sprintf("%s%s (%s)", prefix, s.Label, s.ID)
}

func formatSnapshotDiffRow(r diag.SnapshotDiffRow, useHex bool) string {
	leftVal, rightVal := "-", "-"
	if r.Left != nil {
		if useHex {
			leftVal = r.Left.HexText
		} else {
			leftVal = r.Left.ScaledText
		}
	}
	if r.Right != nil {
		if useHex {
			rightVal = r.Right.HexText
		} else {
			rightVal = r.Right.ScaledText
		}
	}
	name := r.Key.Name
	if name == "" {
		name = fmt.Sprintf("%s:%d", r.Key.Area, r.Key.Offset)
	}
	return fmt.Sprintf("[%s] Slave %d · %s | %s -> %s | %s",
		r.Status, r.Key.SlaveID, name, leftVal, rightVal, r.DeltaText)
}
