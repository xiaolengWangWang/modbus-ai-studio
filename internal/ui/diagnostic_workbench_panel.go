package ui

import (
	"fmt"
	"image/color"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"modbus-ai-studio/internal/diag"
)

// WorkbenchSubView identifies one of the three sub-views inside the single
// non-modal DiagnosticWorkbenchPanel defined in design v2.8.12.
type WorkbenchSubView string

const (
	SubViewRules    WorkbenchSubView = "rules"    // 规则预判（默认排障视图）
	SubViewSnapshot WorkbenchSubView = "snapshot" // 快照对比（默认对比视图）
	SubViewBundle   WorkbenchSubView = "bundle"   // AI 证据包（只读预览与交接）
)

// DiffStatusFilter narrows snapshot diff rows by change category.
type DiffStatusFilter string

const (
	DiffFilterAll      DiffStatusFilter = "all"
	DiffFilterModified DiffStatusFilter = "modified"
	DiffFilterAdded    DiffStatusFilter = "added"
	DiffFilterRemoved  DiffStatusFilter = "removed"
	DiffFilterFaulted  DiffStatusFilter = "faulted"
)

// DiagnosticWorkbenchPanel merges rule pre-checks, snapshot diffing, and read-only AI
// context packaging into a single dock tab with low-frequency controls hidden by default.
type DiagnosticWorkbenchPanel struct {
	root    fyne.CanvasObject
	store   *diag.SnapshotStore
	subView WorkbenchSubView
	active  bool // false when dock is collapsed or tab is hidden; pauses live diff recompute

	// Shared header & compact KPI strip
	targetLbl   *widget.Label
	baselineLbl *widget.Label
	captureBtn  *widget.Button
	rulesBtn    *widget.Button
	snapshotBtn *widget.Button
	bundleBtn   *widget.Button

	kpiModBg  *canvas.Rectangle
	kpiModLbl *widget.Label
	kpiAddBg  *canvas.Rectangle
	kpiAddLbl *widget.Label
	kpiRemBg  *canvas.Rectangle
	kpiRemLbl *widget.Label
	kpiErrBg  *canvas.Rectangle
	kpiErrLbl *widget.Label

	subViewStack *fyne.Container

	// Sub-view 1: Rules & packet summary
	findingsLbl   *widget.Label
	framesLbl     *widget.Label
	rulesPreview  *widget.Entry
	currentBundle diag.DiagnosticBundle

	// Sub-view 2: Snapshot diff
	leftSel     *widget.Select
	rightSel    *widget.Select
	filterSel   *widget.Select
	onlyChgChk  *widget.Check
	summaryLbl  *widget.Label
	exportBtn   *widget.Button
	diffList    *widget.List
	snapshots   []diag.PointSnapshot
	rawDiffRows []diag.SnapshotDiffRow
	diffRows    []diag.SnapshotDiffRow
	diffFilter  DiffStatusFilter
	syncing     bool
	diffDirty   bool

	// Sub-view 3: AI bundle handoff
	bundleBox *widget.Entry
	sendAIBtn *widget.Button
	statusLbl *widget.Label

	onCapture   func(label string) diag.PointSnapshot
	onInspect   func(diag.SnapshotDiffRow)
	onExportCSV func([]byte)
	onSendToAI  func(bundle diag.DiagnosticBundle, formattedContext string)
	onCopy      func(formattedContext string)
}

// NewDiagnosticWorkbenchPanel constructs the streamlined v2.8.12 diagnostic workbench panel.
func NewDiagnosticWorkbenchPanel(
	store *diag.SnapshotStore,
	onCapture func(label string) diag.PointSnapshot,
	onInspect func(diag.SnapshotDiffRow),
	onExportCSV func([]byte),
	onSendToAI func(bundle diag.DiagnosticBundle, formattedContext string),
	onCopy func(formattedContext string),
) *DiagnosticWorkbenchPanel {
	if store == nil {
		store = diag.NewSnapshotStore(20)
	}
	p := &DiagnosticWorkbenchPanel{
		store:       store,
		subView:     SubViewRules,
		diffFilter:  DiffFilterAll,
		active:      true,
		syncing:     true,
		onCapture:   onCapture,
		onInspect:   onInspect,
		onExportCSV: onExportCSV,
		onSendToAI:  onSendToAI,
		onCopy:      onCopy,
	}

	p.targetLbl = widget.NewLabel("目标：未锁定")
	p.targetLbl.Wrapping = fyne.TextWrapWord
	p.targetLbl.TextStyle = fyne.TextStyle{Bold: true}

	p.baselineLbl = widget.NewLabel("快照：0")
	p.baselineLbl.Wrapping = fyne.TextWrapWord

	p.statusLbl = widget.NewLabel("就绪")
	p.statusLbl.Wrapping = fyne.TextWrapWord

	p.captureBtn = widget.NewButton("拍快照", func() {
		if p.onCapture != nil {
			snap := p.onCapture("")
			if snap.ID != "" {
				p.RefreshSnapshots(snap.ID)
				p.setStatus("已拍快照")
				return
			}
		}
		snap := p.store.Capture("", diag.SnapshotSourceManual, nil, time.Now())
		p.RefreshSnapshots(snap.ID)
		p.setStatus("已拍快照")
	})
	p.captureBtn.Importance = widget.HighImportance

	p.rulesBtn = widget.NewButton("规则", func() { p.SetSubView(SubViewRules) })
	p.snapshotBtn = widget.NewButton("对比", func() { p.SetSubView(SubViewSnapshot) })
	p.bundleBtn = widget.NewButton("AI 包", func() { p.SetSubView(SubViewBundle) })

	// Compact KPI pills (color + label + count, never color-only)
	var modChip, addChip, remChip, errChip fyne.CanvasObject
	p.kpiModBg, p.kpiModLbl, modChip = newKPIBadge("变更", "0", DefaultHighlightPalette(false).Up)
	p.kpiAddBg, p.kpiAddLbl, addChip = newKPIBadge("新增", "0", DefaultHighlightPalette(false).Flip)
	p.kpiRemBg, p.kpiRemLbl, remChip = newKPIBadge("移除", "0", DefaultHighlightPalette(false).Down)
	p.kpiErrBg, p.kpiErrLbl, errChip = newKPIBadge("异常", "0", DefaultHighlightPalette(false).Error)
	kpiStrip := container.New(flowLayout{}, modChip, addChip, remChip, errChip)

	// Sub-view 1: Rules (high-frequency read-only preview)
	p.findingsLbl = widget.NewLabel("规则：暂无")
	p.findingsLbl.Wrapping = fyne.TextWrapWord
	p.framesLbl = widget.NewLabel("报文：暂无")
	p.framesLbl.Wrapping = fyne.TextWrapWord
	p.rulesPreview = widget.NewMultiLineEntry()
	p.rulesPreview.SetMinRowsVisible(6)
	p.rulesPreview.Wrapping = fyne.TextWrapWord
	rulesScroll := container.NewScroll(p.rulesPreview)
	rulesScroll.SetMinSize(fyne.NewSize(1, 84))
	rulesView := container.NewBorder(
		container.NewVBox(p.findingsLbl, p.framesLbl),
		nil, nil, nil,
		rulesScroll,
	)

	// Sub-view 2: Snapshot diff
	p.leftSel = widget.NewSelect(nil, func(string) {
		if !p.syncing {
			p.diffDirty = true
			p.RecomputeDiff()
		}
	})
	p.rightSel = widget.NewSelect(nil, func(string) {
		if !p.syncing {
			p.diffDirty = true
			p.RecomputeDiff()
		}
	})
	filterLabels := []string{"全部", "变更", "新增", "移除", "异常"}
	p.filterSel = widget.NewSelect(filterLabels, func(val string) {
		switch val {
		case "变更":
			p.diffFilter = DiffFilterModified
		case "新增":
			p.diffFilter = DiffFilterAdded
		case "移除":
			p.diffFilter = DiffFilterRemoved
		case "异常":
			p.diffFilter = DiffFilterFaulted
		default:
			p.diffFilter = DiffFilterAll
		}
		if !p.syncing {
			p.applyDiffFilter()
		}
	})
	p.filterSel.SetSelected("全部")

	p.onlyChgChk = widget.NewCheck("仅变化", func(bool) {
		if !p.syncing {
			p.diffDirty = true
			p.RecomputeDiff()
		}
	})
	p.onlyChgChk.SetChecked(true)

	p.exportBtn = widget.NewButton("导出 CSV", func() {
		data, err := p.ExportDiffCSV()
		if err != nil || len(data) == 0 {
			p.setStatus("无差异可导出")
			return
		}
		if p.onExportCSV != nil {
			p.onExportCSV(data)
		}
		p.setStatus(fmt.Sprintf("已导出 %dB", len(data)))
	})
	p.exportBtn.Hide()
	p.summaryLbl = widget.NewLabel("暂无对比结果")
	p.summaryLbl.Wrapping = fyne.TextWrapWord

	p.diffList = widget.NewList(
		func() int { return len(p.diffRows) },
		func() fyne.CanvasObject {
			bg := canvas.NewRectangle(colorTransparent())
			lbl := widget.NewLabel("")
			lbl.Wrapping = fyne.TextWrapWord
			return container.NewStack(bg, container.NewPadded(lbl))
		},
		func(id widget.ListItemID, obj fyne.CanvasObject) {
			if id < 0 || id >= len(p.diffRows) {
				return
			}
			stack := obj.(*fyne.Container)
			bg := stack.Objects[0].(*canvas.Rectangle)
			lbl := stack.Objects[1].(*fyne.Container).Objects[0].(*widget.Label)
			row := p.diffRows[id]
			lbl.SetText(formatSnapshotDiffRow(row, false))
			bg.FillColor = diffRowTint(row.Status)
			bg.Refresh()
		},
	)
	p.diffList.OnSelected = func(id widget.ListItemID) {
		if id < 0 || id >= len(p.diffRows) || p.onInspect == nil {
			return
		}
		p.onInspect(p.diffRows[id])
	}

	diffBar := container.New(flowLayout{},
		fixed(145, p.leftSel),
		fixed(145, p.rightSel),
		fixed(105, p.filterSel),
		p.onlyChgChk,
		p.exportBtn,
	)
	snapshotView := container.NewBorder(
		container.NewVBox(diffBar, p.summaryLbl),
		nil, nil, nil,
		p.diffList,
	)

	// Sub-view 3: AI bundle handoff (primary action only)
	p.sendAIBtn = widget.NewButton("发送 AI 分析", func() {
		text := p.FormattedContext()
		if strings.TrimSpace(text) == "" {
			p.setStatus("证据包为空")
			return
		}
		if p.onSendToAI != nil {
			p.onSendToAI(p.currentBundle, text)
		}
		p.setStatus("已交接 AI 预览")
	})
	p.sendAIBtn.Importance = widget.HighImportance
	p.sendAIBtn.Hide()

	p.bundleBox = widget.NewMultiLineEntry()
	p.bundleBox.SetMinRowsVisible(8)
	p.bundleBox.Wrapping = fyne.TextWrapWord
	bundleScroll := container.NewScroll(p.bundleBox)
	bundleScroll.SetMinSize(fyne.NewSize(1, 96))
	bundleView := container.NewBorder(
		container.New(flowLayout{}, p.sendAIBtn),
		nil, nil, nil,
		bundleScroll,
	)

	p.subViewStack = container.NewStack(rulesView, snapshotView, bundleView)
	p.subViewStack.Objects[0].Show()
	p.subViewStack.Objects[1].Hide()
	p.subViewStack.Objects[2].Hide()

	topBar := container.New(flowLayout{},
		p.rulesBtn,
		p.snapshotBtn,
		p.bundleBtn,
		p.captureBtn,
	)
	metaRow := container.New(flowLayout{}, p.targetLbl, p.baselineLbl)
	header := container.NewVBox(
		topBar,
		metaRow,
		kpiStrip,
		widget.NewSeparator(),
	)
	footer := container.NewVBox(
		widget.NewSeparator(),
		p.statusLbl,
	)
	content := container.NewPadded(container.NewBorder(header, footer, nil, nil, p.subViewStack))
	scroll := container.NewScroll(content)
	scroll.SetMinSize(fyne.NewSize(1, 80))
	p.root = scroll
	p.syncing = false
	p.syncSubViewButtons()
	p.RefreshSnapshots("")
	return p
}

// Object returns the root Fyne canvas object for embedding in the single dock tab.
func (p *DiagnosticWorkbenchPanel) Object() fyne.CanvasObject {
	return p.root
}

// SubView returns the currently active internal sub-view.
func (p *DiagnosticWorkbenchPanel) SubView() WorkbenchSubView {
	return p.subView
}

// SetActive pauses expensive diff recomputation when the dock is collapsed or hidden.
func (p *DiagnosticWorkbenchPanel) SetActive(active bool) {
	p.active = active
	if !active {
		p.setStatus("已折叠 · 暂停对比")
		return
	}
	if p.subView == SubViewSnapshot && p.diffDirty {
		p.RecomputeDiff()
	} else {
		p.setStatus("就绪")
	}
}

// SetSubView switches among rules, snapshot diff, and AI bundle sub-views without
// changing the outer DocTabs tab.
func (p *DiagnosticWorkbenchPanel) SetSubView(view WorkbenchSubView) {
	switch view {
	case SubViewSnapshot, SubViewBundle:
		p.subView = view
	default:
		p.subView = SubViewRules
	}

	if p.subViewStack != nil && len(p.subViewStack.Objects) == 3 {
		p.subViewStack.Objects[0].Hide()
		p.subViewStack.Objects[1].Hide()
		p.subViewStack.Objects[2].Hide()
		switch p.subView {
		case SubViewRules:
			p.subViewStack.Objects[0].Show()
		case SubViewSnapshot:
			p.subViewStack.Objects[1].Show()
			if p.active && p.diffDirty {
				p.RecomputeDiff()
			}
		case SubViewBundle:
			p.subViewStack.Objects[2].Show()
		}
		p.subViewStack.Refresh()
	}
	p.syncSubViewButtons()
}

// SetBundle updates the diagnostic findings and AI bundle preview.
func (p *DiagnosticWorkbenchPanel) SetBundle(bundle diag.DiagnosticBundle) {
	p.currentBundle = bundle
	target := bundle.Target.Name
	if target == "" {
		target = fmt.Sprintf("%s:%d", bundle.Target.Area, bundle.Target.Offset)
	}
	p.targetLbl.SetText(fmt.Sprintf("目标：Slave %d · %s（%s）",
		bundle.Target.SlaveID, target, emptyOr(bundle.PointMeta.Quality, "ok")))

	if len(bundle.RuleFindings) == 0 {
		p.findingsLbl.SetText("规则：无异常")
	} else {
		parts := make([]string, 0, len(bundle.RuleFindings))
		for _, f := range bundle.RuleFindings {
			parts = append(parts, fmt.Sprintf("[%s] %s", strings.ToUpper(string(f.Severity)), f.Title))
		}
		p.findingsLbl.SetText("规则：" + strings.Join(parts, "；"))
	}

	p.framesLbl.SetText("报文：" + emptyOr(bundle.PacketLookup, "无"))
	formatted := bundle.FormatPromptContext()
	p.rulesPreview.SetText(formatted)
	p.bundleBox.SetText(formatted)
	p.sendAIBtn.Show()
	p.setStatus(fmt.Sprintf("命中 %d 条规则", len(bundle.RuleFindings)))
}

// Bundle returns the active DiagnosticBundle.
func (p *DiagnosticWorkbenchPanel) Bundle() diag.DiagnosticBundle {
	return p.currentBundle
}

// FormattedContext returns the previewed diagnostic text for copying or read-only AI analysis.
func (p *DiagnosticWorkbenchPanel) FormattedContext() string {
	if strings.TrimSpace(p.bundleBox.Text) != "" {
		return p.bundleBox.Text
	}
	return p.currentBundle.FormatPromptContext()
}

// RefreshSnapshots reloads snapshot selectors and recomputes diff if snapshot view is active.
func (p *DiagnosticWorkbenchPanel) RefreshSnapshots(preferredRightID string) {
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
		p.baselineLbl.SetText("快照：0")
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
		baseTag := ""
		if hasBase {
			baseTag = " · 基准已锁定"
		}
		p.baselineLbl.SetText(fmt.Sprintf("快照：%d%s", len(p.snapshots), baseTag))
	}
	p.syncing = false
	p.diffDirty = true
	if p.active && p.subView == SubViewSnapshot {
		p.RecomputeDiff()
	}
}

// RecomputeDiff updates rawDiffRows and filtered diffRows between selected snapshots.
func (p *DiagnosticWorkbenchPanel) RecomputeDiff() {
	if !p.active {
		p.diffDirty = true
		return
	}
	if !p.diffDirty && p.rawDiffRows != nil {
		return
	}
	left, hasL := p.selectedSnapshot(p.leftSel)
	right, hasR := p.selectedSnapshot(p.rightSel)
	if !hasL || !hasR {
		p.rawDiffRows = nil
		p.diffRows = nil
		p.diffDirty = false
		p.updateKPIs(0, 0, 0, 0)
		p.summaryLbl.SetText("至少保留 1 份快照")
		p.exportBtn.Hide()
		p.diffList.Refresh()
		return
	}

	opts := diag.DiffOptions{
		OnlyChanged: p.onlyChgChk.Checked,
		CompareHex:  false,
	}
	p.rawDiffRows = diag.DiffSnapshots(left, right, opts)
	p.diffDirty = false

	var modCount, addCount, remCount, errCount int
	for _, r := range p.rawDiffRows {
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
	p.updateKPIs(modCount, addCount, remCount, errCount)
	p.summaryLbl.SetText(fmt.Sprintf("%s vs %s · %d 条", left.Label, right.Label, len(p.rawDiffRows)))
	p.applyDiffFilter()
}

func (p *DiagnosticWorkbenchPanel) applyDiffFilter() {
	if len(p.rawDiffRows) == 0 {
		p.diffRows = nil
		if p.exportBtn != nil {
			p.exportBtn.Hide()
		}
		if p.diffList != nil {
			p.diffList.Refresh()
		}
		return
	}
	filtered := make([]diag.SnapshotDiffRow, 0, len(p.rawDiffRows))
	for _, r := range p.rawDiffRows {
		switch p.diffFilter {
		case DiffFilterModified:
			if r.Status == diag.DiffModified {
				filtered = append(filtered, r)
			}
		case DiffFilterAdded:
			if r.Status == diag.DiffAdded {
				filtered = append(filtered, r)
			}
		case DiffFilterRemoved:
			if r.Status == diag.DiffRemoved {
				filtered = append(filtered, r)
			}
		case DiffFilterFaulted:
			if r.Status == diag.DiffFaulted {
				filtered = append(filtered, r)
			}
		default:
			filtered = append(filtered, r)
		}
	}
	p.diffRows = filtered
	if len(p.diffRows) == 0 {
		p.exportBtn.Hide()
	} else {
		p.exportBtn.Show()
	}
	p.diffList.Refresh()
}

func (p *DiagnosticWorkbenchPanel) updateKPIs(modCount, addCount, remCount, errCount int) {
	if p.kpiModLbl == nil {
		return
	}
	p.kpiModLbl.SetText(fmt.Sprintf("变更 %d", modCount))
	p.kpiAddLbl.SetText(fmt.Sprintf("新增 %d", addCount))
	p.kpiRemLbl.SetText(fmt.Sprintf("移除 %d", remCount))
	p.kpiErrLbl.SetText(fmt.Sprintf("异常 %d", errCount))
}

// DiffRows returns a copy of the currently displayed diff rows.
func (p *DiagnosticWorkbenchPanel) DiffRows() []diag.SnapshotDiffRow {
	return append([]diag.SnapshotDiffRow(nil), p.diffRows...)
}

// ExportDiffCSV formats the current displayed diff rows as a UTF-8 BOM CSV byte slice.
func (p *DiagnosticWorkbenchPanel) ExportDiffCSV() ([]byte, error) {
	if len(p.diffRows) == 0 {
		return nil, nil
	}
	return diag.FormatSnapshotDiffCSV(p.diffRows, false)
}

func (p *DiagnosticWorkbenchPanel) setStatus(msg string) {
	if p.statusLbl != nil {
		p.statusLbl.SetText(msg)
	}
}

func (p *DiagnosticWorkbenchPanel) selectedSnapshot(sel *widget.Select) (diag.PointSnapshot, bool) {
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

func (p *DiagnosticWorkbenchPanel) syncSubViewButtons() {
	if p.rulesBtn == nil {
		return
	}
	setImp := func(btn *widget.Button, active bool) {
		if active {
			btn.Importance = widget.HighImportance
		} else {
			btn.Importance = widget.MediumImportance
		}
		btn.Refresh()
	}
	setImp(p.rulesBtn, p.subView == SubViewRules)
	setImp(p.snapshotBtn, p.subView == SubViewSnapshot)
	setImp(p.bundleBtn, p.subView == SubViewBundle)
}

func newKPIBadge(title, count string, fill color.Color) (*canvas.Rectangle, *widget.Label, fyne.CanvasObject) {
	bg := canvas.NewRectangle(fill)
	bg.CornerRadius = theme.InputRadiusSize()
	lbl := widget.NewLabel(fmt.Sprintf("%s %s", title, count))
	lbl.TextStyle = fyne.TextStyle{Bold: true}
	chip := container.NewStack(bg, container.NewPadded(lbl))
	return bg, lbl, chip
}

func diffRowTint(status diag.DiffStatus) color.Color {
	pal := DefaultHighlightPalette(false)
	switch status {
	case diag.DiffModified:
		return pal.Up
	case diag.DiffAdded:
		return pal.Flip
	case diag.DiffRemoved:
		return pal.Down
	case diag.DiffFaulted:
		return pal.Error
	default:
		return colorTransparent()
	}
}

func colorTransparent() color.Color {
	return color.NRGBA{}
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

func emptyOr(s, fallback string) string {
	if strings.TrimSpace(s) == "" {
		return fallback
	}
	return strings.TrimSpace(s)
}
