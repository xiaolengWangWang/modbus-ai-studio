package ui

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/widget"
)

// registerProbePanel 把寄存器检测的参数、实时进度和结果直接嵌在底部标签页里，
// 不再用模态对话框挡住读取窗口；切换到其他标签页时检测继续，完成后在标签标题提示。
type registerProbePanel struct {
	ws *Workspace

	root          fyne.CanvasObject
	controls      *fyne.Container
	scroll        *container.Scroll
	body          *fyne.Container
	actions       *fyne.Container
	slave         *widget.Entry
	fn            *widget.Select
	mode          *widget.Select
	addr          *widget.Entry
	qty           *widget.Entry
	startBtn      *widget.Button
	stopBtn       *widget.Button
	preview       *widget.Label
	errLbl        *widget.Label
	runBox        *fyne.Container
	runTitle      *widget.Label
	runTarget     *widget.Label
	prog          *widget.ProgressBar
	runStatus     *widget.Label
	resultBox     *fyne.Container
	resultHeading *widget.Label
	summary       *widget.Label
	resultText    *widget.Label

	syncing    bool
	edited     bool
	unseen     bool
	unseenWarn bool
}

func newRegisterProbePanel(ws *Workspace) *registerProbePanel {
	p := &registerProbePanel{ws: ws}
	d := defaultDef()
	p.slave = intEntry(int(d.Slave))
	p.addr = intEntry(int(d.Start))
	p.qty = intEntry(d.Qty)

	names := make([]string, 0, len(readFuncs))
	for _, f := range readFuncs {
		names = append(names, f.String())
	}
	p.fn = widget.NewSelect(names, func(string) {
		if p.syncing {
			return
		}
		p.edited = true
		p.setError("")
		p.refreshValidation()
	})
	p.mode = widget.NewSelect(probeModeNames, func(string) {
		if p.syncing {
			return
		}
		p.edited = true
		p.setError("")
		p.applyControlStates()
	})
	onEntryChanged := func(string) {
		if p.syncing {
			return
		}
		p.edited = true
		p.setError("")
		p.refreshValidation()
	}
	for _, e := range []*widget.Entry{p.slave, p.addr, p.qty} {
		e.OnChanged = onEntryChanged
	}

	p.startBtn = widget.NewButton("开始检测", p.start)
	p.startBtn.Importance = widget.HighImportance
	p.stopBtn = widget.NewButton("停止", p.stop)
	p.stopBtn.Importance = widget.DangerImportance
	p.stopBtn.Hide()

	// 保持 slave / addr / qty 与 fn / mode 的树内顺序稳定，各字段和标签成组换行。
	p.controls = container.New(flowLayout{},
		container.NewHBox(widget.NewLabel("Slave ID"), fixed(58, p.slave)),
		container.NewHBox(widget.NewLabel("功能码"), fixed(168, p.fn)),
		container.NewHBox(widget.NewLabel("检测方式"), fixed(210, p.mode)),
		container.NewHBox(widget.NewLabel("起始 Offset"), fixed(88, p.addr)),
		container.NewHBox(widget.NewLabel("数量"), fixed(72, p.qty)),
		p.startBtn,
		p.stopBtn,
	)

	p.preview = widget.NewLabel("")
	p.preview.Wrapping = fyne.TextWrapWord

	p.errLbl = widget.NewLabel("")
	p.errLbl.Wrapping = fyne.TextWrapWord
	p.errLbl.Importance = widget.DangerImportance
	p.errLbl.Hide()

	p.runTitle = widget.NewLabelWithStyle("", fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	p.runTitle.Wrapping = fyne.TextWrapWord
	p.runTarget = widget.NewLabel("")
	p.runTarget.Wrapping = fyne.TextWrapWord
	p.prog = widget.NewProgressBar()
	p.runStatus = widget.NewLabel("")
	p.runStatus.Wrapping = fyne.TextWrapWord
	p.runBox = container.New(toolbarLayout{}, widget.NewSeparator(), p.runTitle, p.runTarget, p.prog, p.runStatus)
	p.runBox.Hide()

	p.resultHeading = widget.NewLabel("")
	p.resultHeading.Wrapping = fyne.TextWrapWord
	p.resultHeading.Importance = widget.LowImportance
	p.summary = widget.NewLabelWithStyle("", fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	p.summary.Wrapping = fyne.TextWrapWord
	p.resultText = widget.NewLabel("")
	p.resultText.Wrapping = fyne.TextWrapWord
	p.resultBox = container.New(toolbarLayout{}, widget.NewSeparator(), p.resultHeading, p.summary, p.resultText)
	p.resultBox.Hide()

	p.actions = container.New(flowLayout{})
	p.actions.Hide()

	// 窄窗折行时把参数栏、说明、进度/结果与操作栏统一放进 wrappingScrollLayout，避免压没滚动区或裁切按钮。
	p.body = container.New(toolbarLayout{}, p.controls, p.preview, p.errLbl, p.runBox, p.resultBox, p.actions)
	p.root = newWrappingScroll(p.body)
	p.scroll = p.root.(*fyne.Container).Layout.(wrappingScrollLayout).scroll

	p.syncFromWorkspace()
	return p
}

// openRegisterProbe 展开并切到底部「检测寄存器」标签页；未运行检测时按当前读取窗口与点表同步默认范围。
func (ws *Workspace) openRegisterProbe() {
	p := ws.probePanel
	if !ws.probeRunning {
		p.syncFromWorkspace()
	}
	ws.revealProbeTab()
	if !ws.probeRunning {
		if _, err := ws.probeConfig(); err != nil {
			p.setError(err.Error())
		} else {
			p.setError("")
		}
	}
}

func (ws *Workspace) probeTabVisible() bool {
	return ws.detailsSplit != nil && ws.detailsSplit.Visible() && ws.tabs != nil && ws.tabs.Selected() == ws.probeTab
}

func (ws *Workspace) revealProbeTab() {
	if ws.tabs == nil || ws.probeTab == nil {
		return
	}
	if ws.detailsSplit != nil && !ws.detailsSplit.Visible() {
		ws.setDetailsShown(true)
	}
	if ws.tabs.Selected() != ws.probeTab {
		ws.tabs.Select(ws.probeTab)
		return
	}
	ws.probePanel.onSelected()
}

func (p *registerProbePanel) onSelected() {
	p.clearUnseen()
	if !p.ws.probeRunning && !p.edited {
		p.syncFromWorkspace()
	}
}

func (p *registerProbePanel) onPointsChanged() {
	if p.ws.probeRunning {
		return
	}
	if !p.edited {
		p.syncFromWorkspace()
		return
	}
	p.applyControlStates()
}

func (p *registerProbePanel) syncFromWorkspace() {
	d := defaultDef()
	if w := p.ws.current(); w != nil {
		d = w.def
	}
	initialMode := probeAuto
	if _, _, ok := pointProbeDef(p.ws.points, d); ok {
		initialMode = probePoints
	}
	p.syncing = true
	p.slave.SetText(strconv.Itoa(int(d.Slave)))
	p.fn.SetSelected(d.Function.String())
	p.mode.SetSelected(probeModeNames[initialMode])
	p.addr.SetText(strconv.Itoa(int(d.Start)))
	p.qty.SetText(strconv.Itoa(d.Qty))
	p.syncing = false
	p.edited = false
	p.applyControlStates()
}

func (p *registerProbePanel) modeOf() probeMode {
	return probeMode(max(0, slices.Index(probeModeNames, p.mode.Selected)))
}

// definition 返回要检测的范围；按点表分段或逐点独立验证时取点表里该功能码数据区的全部点，不用填起始地址和数量。
func (p *registerProbePanel) definition() (readDef, []probeSegment, error) {
	sv, err := strconv.Atoi(strings.TrimSpace(p.slave.Text))
	if err != nil || sv < 1 || sv > 255 {
		return readDef{}, nil, errors.New("Slave ID 应为 1–255")
	}
	nd := readDef{Slave: byte(sv), Function: funcByName(p.fn.Selected)}
	if p.modeOf().UsesPoints() {
		pd, segs, ok := pointProbeDef(p.ws.points, nd)
		if !ok {
			return nd, nil, fmt.Errorf("点表里没有 %s 能读的点：先导入点表，或换功能码", nd.Function)
		}
		return pd, segs, validateProbeDef(pd)
	}
	offset, err := probeOffset(p.addr.Text)
	if err != nil {
		return readDef{}, nil, err
	}
	n, err := strconv.Atoi(strings.TrimSpace(p.qty.Text))
	if err != nil {
		return readDef{}, nil, errors.New("检测数量应为正整数")
	}
	nd.Start, nd.Qty = offset, n
	return nd, nil, validateProbeDef(nd)
}

func (p *registerProbePanel) applyControlStates() {
	if p.ws.probeRunning {
		p.slave.Disable()
		p.fn.Disable()
		p.mode.Disable()
		p.addr.Disable()
		p.qty.Disable()
		p.startBtn.Disable()
		return
	}
	p.slave.Enable()
	p.fn.Enable()
	p.mode.Enable()
	if p.modeOf().UsesPoints() { // 范围按点表算，起始地址和数量不用填
		p.addr.Disable()
		p.qty.Disable()
	} else {
		p.addr.Enable()
		p.qty.Enable()
	}
	p.refreshValidation()
}

func (p *registerProbePanel) refreshValidation() {
	nd, segs, err := p.definition()
	mode := p.modeOf()
	switch {
	case err != nil:
		p.preview.SetText(err.Error())
	case mode.UsesPoints():
		points := 0
		var spans []string
		for _, s := range segs {
			points += len(s.Points)
			if len(spans) < 6 {
				spans = append(spans, refSpan(nd.area(), nd.Start+uint16(s.Start), s.N))
			}
		}
		if len(segs) > len(spans) {
			spans = append(spans, "……")
		}
		if mode == probeEachPoint {
			p.preview.SetText(fmt.Sprintf("逐点独立验证：%d 个点，地址相连的合成一段，共 %d 段：%s\n先每段整段读一次，再每个点按自己的宽度单独读一次，共 %d 次请求；"+
				"对照两者，找出整段有返回、单独却读不通的点。", points, len(segs), strings.Join(spans, "、"), len(segs)+points))
			break
		}
		p.preview.SetText(fmt.Sprintf("按点表分段：%d 个点，地址相连的合成一段，共 %d 段：%s\n每段一次读完；读不通的段逐点再读，找出无效的点。整段读通的段不逐点核实。",
			points, len(segs), strings.Join(spans, "、")))
	case mode == probeSingle:
		p.preview.SetText(fmt.Sprintf("逐个寄存器：%s 共 %d 个地址，每个地址单独读一次，找出全部读不通的地址。\nOffset 从 0 起始，例如保持寄存器 40001 对应 Offset 0。",
			refSpan(nd.area(), nd.Start, nd.Qty), nd.Qty))
	case mode == probeQuick:
		unit := "按单个寄存器"
		if us := quickUnits(p.ws.points, nd); len(us) > 0 && us[0].P != nil {
			unit = fmt.Sprintf("按点表里的 %d 个点", len(us))
		}
		p.preview.SetText(fmt.Sprintf("快速排查：先批量读 %s（%d 次请求），%s，从批量返回全为 0 的段里抽查最多 %d 个单独读，"+
			"读不通时加控制点和边界对照；验证请求最多 %d 次。只抽样，不能列出全部读不通的点。\nOffset 从 0 起始，例如保持寄存器 40001 对应 Offset 0。",
			refSpan(nd.area(), nd.Start, nd.Qty), (nd.Qty+nd.maxQty()-1)/nd.maxQty(), unit, quickCandidates, quickBudget))
	default:
		p.preview.SetText(fmt.Sprintf("检测 %s · Offset %d–%d\n正常段批量验证，异常段定位到单个地址；超时后继续检测。\nOffset 从 0 起始，例如保持寄存器 40001 对应 Offset 0。",
			refSpan(nd.area(), nd.Start, nd.Qty), nd.Start, int(nd.Start)+nd.Qty-1))
	}
	if err != nil {
		p.preview.Importance = widget.DangerImportance
		p.startBtn.Disable()
	} else {
		p.preview.Importance = widget.MediumImportance
		if !p.ws.probeRunning {
			p.startBtn.Enable()
		}
	}
	p.preview.Refresh()
	p.relayout()
}

func (p *registerProbePanel) relayout() {
	if p.root != nil && p.root.Size().Width > 0 {
		p.root.Refresh()
	}
}

func (p *registerProbePanel) setError(msg string) {
	p.errLbl.SetText(msg)
	if msg == "" {
		p.errLbl.Hide()
	} else {
		p.errLbl.Show()
	}
	p.relayout()
}

func (p *registerProbePanel) start() {
	if p.ws.probeRunning || p.ws.closed {
		return
	}
	nd, segs, err := p.definition()
	if err != nil {
		p.setError(err.Error())
		return
	}
	p.setError("")
	p.ws.runRegisterProbeMode(nil, nd, p.modeOf(), segs)
}

func (p *registerProbePanel) stop() {
	if p.ws.probeCancel == nil {
		return
	}
	p.ws.probeCancel()
	p.stopBtn.Disable()
	p.runStatus.SetText("正在停止，保留已完成的结果…")
}

func (p *registerProbePanel) showRunning(title string, d readDef, total int, initial string) {
	p.unseen = false
	p.unseenWarn = false
	p.setError("")
	p.resultBox.Hide()
	p.actions.Objects = nil
	p.actions.Hide()
	p.actions.Refresh()
	p.runTitle.SetText("检测寄存器 · " + title)
	p.runTarget.SetText(fmt.Sprintf("Slave %d · %s · %s", d.Slave, d.Function, refSpan(d.area(), d.Start, d.Qty)))
	p.prog.Max = float64(max(1, total))
	p.prog.SetValue(0)
	p.runStatus.SetText(initial)
	p.runBox.Show()
	p.applyControlStates()
	p.stopBtn.Enable()
	p.stopBtn.Show()
	p.updateTabTitle()
	p.root.Refresh()
	p.scroll.ScrollToTop()
}

func (p *registerProbePanel) updateProgress(n int, status string) {
	p.prog.SetValue(float64(n))
	p.runStatus.SetText(status)
	p.relayout()
}

func (p *registerProbePanel) updateStatus(status string) {
	p.runStatus.SetText(status)
	p.relayout()
}

func (p *registerProbePanel) finishRunning() {
	p.runBox.Hide()
	p.stopBtn.Disable()
	p.stopBtn.Hide()
	p.applyControlStates()
	p.updateTabTitle()
	p.root.Refresh()
}

func (p *registerProbePanel) showResult(d readDef, out probeOutput, buttons []fyne.CanvasObject, reveal bool) {
	p.setError("")
	p.resultHeading.SetText(fmt.Sprintf("探测结果 · Slave %d · %s · %s", d.Slave, d.Function, refSpan(d.area(), d.Start, d.Qty)))
	p.summary.SetText(out.Summary)
	if out.Warn {
		p.summary.Importance = widget.WarningImportance
	} else {
		p.summary.Importance = widget.MediumImportance
	}
	p.summary.Refresh()
	p.resultText.SetText(out.Text)
	p.resultBox.Show()
	p.actions.Objects = buttons
	if len(buttons) > 0 {
		p.actions.Show()
	} else {
		p.actions.Hide()
	}
	p.actions.Refresh()
	if reveal {
		p.ws.revealProbeTab()
	}
	if p.ws.probeTabVisible() {
		p.unseen = false
		p.unseenWarn = false
	} else {
		p.unseen = true
		p.unseenWarn = out.Warn
	}
	p.updateTabTitle()
	p.root.Refresh()
	p.scroll.ScrollToTop()
}

func (p *registerProbePanel) clearUnseen() {
	if !p.unseen {
		return
	}
	p.unseen = false
	p.unseenWarn = false
	p.updateTabTitle()
}

func (p *registerProbePanel) updateTabTitle() {
	if p.ws.tabs == nil || p.ws.probeTab == nil {
		return
	}
	text := "检测寄存器"
	switch {
	case p.ws.probeRunning:
		text = "检测寄存器 (检测中)"
	case p.unseen && p.unseenWarn:
		text = "检测寄存器 (!)"
	case p.unseen:
		text = "检测寄存器 (完成)"
	}
	if p.ws.probeTab.Text != text {
		p.ws.probeTab.Text = text
		p.ws.tabs.Refresh()
	}
}
