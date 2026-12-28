package ui

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"modbus-ai-studio/internal/diag"
	"modbus-ai-studio/internal/modbus"
)

// Work from one locked copy of the last poll. A failed poll can leave good
// register bytes in the cache, so always carry quality and last success time.
func (w *readWindow) diagnosticItems() ([]diag.SnapshotItem, time.Time, error) {
	regs, last, fault := w.snapshot()
	quality := "ok"
	switch {
	case fault != nil:
		quality = fault.Error()
	case len(regs) == 0:
		quality = "尚无数据"
	case w.ws.session == nil || w.ws.session.lost != nil:
		quality = "已断开，缓存值"
	case w.paused:
		quality = "已暂停，缓存值"
	}
	d := w.def
	area := diagAreaName(d.area())
	packetID := w.latestDiagnosticPacketID(fault)
	items := make([]diag.SnapshotItem, 0, d.Qty)
	for i := 0; i < d.Qty; i++ {
		f := w.valueFormat(i)
		if f.start != i {
			continue
		}
		off := d.Start + uint16(i)
		typ := f.kind.dataType()
		if d.bits() {
			typ = modbus.TypeBool
		}
		p := point{Offset: off, Area: d.area(), Type: typ, Order: f.order.For(typ), Scale: 1}
		if f.kind == kindPoint {
			if found, ok := w.ws.points.Get(d.area(), off); ok {
				p = found
			}
		}
		item := diag.SnapshotItem{
			Key:      diag.PointKey{SlaveID: d.Slave, Area: area, Offset: off, Name: strings.TrimSpace(p.Name)},
			DataType: string(p.Type),
			Endian:   string(p.Order),
			Scale:    p.Scale,
			Unit:     p.Unit,
			Quality:  quality,
			PacketID: packetID,
		}
		if end := i + p.Regs(); end <= len(regs) {
			item.RawRegs = regs[i:end:end]
			text, _, err := p.Text(item.RawRegs)
			item.ScaledText = text
			if err != nil {
				item.Quality = err.Error()
			} else if p.Type != typeString {
				v, _, err := p.Value(item.RawRegs)
				item.NumericValue, item.HasNumeric = v, err == nil
			}
		} else if quality == "ok" {
			item.Quality = "寄存器数据不完整"
		}
		items = append(items, item)
	}
	return items, last, fault
}

func (w *readWindow) latestDiagnosticPacketID(fault error) int64 {
	if w == nil {
		return 0
	}
	w.mu.Lock()
	failedReqID := w.failedRequest.RequestID
	lastReqID := w.lastRequestID
	w.mu.Unlock()
	if fault != nil && failedReqID > 0 {
		return int64(failedReqID)
	}
	if fault == nil && lastReqID > 0 {
		return int64(lastReqID)
	}
	if w.ws == nil {
		return 0
	}
	d := w.def
	w.ws.ring.mu.Lock()
	defer w.ws.ring.mu.Unlock()
	if w.ws.ring.n == 0 {
		return 0
	}
	total := len(w.ws.ring.buf)
	count := w.ws.ring.n
	if count > total {
		count = total
	}
	// A failed full read may precede successful split reads. Prefer the
	// newest successful response when the cached request ID is unavailable.
	if runtime.GOOS == "windows" && w.smartPoll && fault == nil {
		for i := w.ws.ring.n - 1; i >= w.ws.ring.n-count; i-- {
			p := w.ws.ring.buf[i%total]
			if p.RequestID == 0 || p.Dir != modbus.DirRX || p.Status != modbus.StatusSuccess ||
				p.IsControl() || p.Slave != d.Slave || p.Function != d.Function ||
				p.Count == 0 || p.Address < d.Start || int(p.Address)+int(p.Count) > int(d.Start)+d.Qty {
				continue
			}
			if s := w.ws.session; s != nil && s.client != nil && p.ConnectionID != s.client.ConnectionID() {
				continue
			}
			return int64(p.RequestID)
		}
		return 0
	}
	for i := count - 1; i >= 0; i-- {
		idx := (w.ws.ring.n - count + i) % total
		p := w.ws.ring.buf[idx]
		if p.RequestID > 0 && p.Slave == d.Slave && p.Function == d.Function &&
			p.Address == d.Start && int(p.Count) == d.Qty {
			return int64(p.RequestID)
		}
	}
	if w.smartPoll {
		end := int(d.Start) + d.Qty
		for i := count - 1; i >= 0; i-- {
			idx := (w.ws.ring.n - count + i) % total
			p := w.ws.ring.buf[idx]
			if p.RequestID > 0 && p.Slave == d.Slave && p.Function == d.Function &&
				p.Count > 0 && p.Address >= d.Start && int(p.Address)+int(p.Count) <= end {
				return int64(p.RequestID)
			}
		}
	}
	return 0
}

func (ws *Workspace) diagnosticDualTrackTimeline(at time.Time) *diag.DualTrackTimeline {
	rec := currentRecorder()
	sid := ws.recID.Load()
	if rec == nil || sid <= 0 {
		return nil
	}
	var from, to time.Time
	if !at.IsZero() {
		from = at.Add(-15 * time.Second)
		to = at.Add(15 * time.Second)
	}
	dual, err := rec.LoadDualTrackSession(context.Background(), "", sid, from, to, 200)
	if err != nil || len(dual.NetworkRecords) == 0 {
		return nil
	}
	in := diag.TimelineInput{SessionID: sid}
	for _, p := range dual.AppPackets {
		var errText string
		if p.Err != nil {
			errText = p.Err.Error()
		}
		in.AppFrames = append(in.AppFrames, diag.TimelineAppFrame{
			Timestamp:    p.Time,
			Direction:    string(p.Dir),
			ConnectionID: p.ConnectionID,
			RequestID:    p.RequestID,
			Slave:        p.Slave,
			Function:     uint8(p.Function),
			Address:      p.Address,
			Count:        p.Count,
			Status:       string(p.Status),
			RTT:          p.RTT,
			ErrText:      errText,
			Raw:          p.Raw,
		})
	}
	for _, nr := range dual.NetworkRecords {
		in.NetworkFrames = append(in.NetworkFrames, diag.TimelineNetworkFrame{
			Timestamp:      nr.Time,
			Direction:      nr.Direction,
			LinkType:       nr.LinkType,
			OriginalLength: nr.OriginalLength,
			Detail:         nr.Detail,
			Raw:            nr.Raw,
		})
	}
	tl := diag.BuildDualTrackTimeline(in)
	return &tl
}

func (ws *Workspace) diagnosticPacketProvider() diag.PacketContextProvider {
	return diag.PacketContextFunc(func(packetID int64, radius int) ([]diag.PacketFrame, error) {
		if packetID <= 0 {
			return nil, nil
		}
		if radius <= 0 {
			radius = 5
		}
		if rec := currentRecorder(); rec != nil {
			pkts, err := rec.ContextAroundRequest(ws.recID.Load(), uint64(packetID), radius)
			if err == nil && len(pkts) > 0 {
				frames := make([]diag.PacketFrame, 0, len(pkts))
				for _, cp := range pkts {
					frames = append(frames, diagnosticPacketFrame(cp.ID, cp.Packet))
				}
				return frames, nil
			}
		}
		if frames := ws.ringContextAroundRequest(uint64(packetID), radius); len(frames) > 0 {
			return frames, nil
		}
		return nil, nil
	})
}

func (ws *Workspace) ringContextAroundRequest(requestID uint64, radius int) []diag.PacketFrame {
	if ws == nil || requestID == 0 {
		return nil
	}
	if radius <= 0 {
		radius = 5
	}
	ws.ring.mu.Lock()
	defer ws.ring.mu.Unlock()

	if ws.ring.n == 0 {
		return nil
	}
	total := len(ws.ring.buf)
	count := ws.ring.n
	if count > total {
		count = total
	}
	ordered := make([]modbus.Packet, count)
	start := ws.ring.n - count
	anchor := -1
	for i := 0; i < count; i++ {
		p := ws.ring.buf[(start+i)%total]
		ordered[i] = p
		if p.RequestID == requestID {
			anchor = i
		}
	}
	if anchor < 0 {
		return nil
	}
	lo := anchor - radius
	if lo < 0 {
		lo = 0
	}
	hi := anchor + radius + 1
	if hi > len(ordered) {
		hi = len(ordered)
	}
	frames := make([]diag.PacketFrame, 0, hi-lo)
	for _, p := range ordered[lo:hi] {
		frames = append(frames, diagnosticPacketFrame(int64(p.RequestID), p))
	}
	return frames
}

func diagnosticPacketFrame(id int64, p modbus.Packet) diag.PacketFrame {
	if id <= 0 && p.RequestID > 0 {
		id = int64(p.RequestID)
	}
	summary := fmt.Sprintf("站号 %d · FC%02d · 地址 %d × %d", p.Slave, p.Function, p.Address, p.Count)
	if p.Status != "" {
		summary += " · " + string(p.Status)
	}
	if p.RTT > 0 {
		summary += fmt.Sprintf(" · %dms", p.RTT.Milliseconds())
	}
	var errText string
	if p.Err != nil {
		errText = strings.TrimSpace(p.Err.Error())
	}
	return diag.PacketFrame{
		ID:        id,
		Timestamp: p.Time,
		Direction: string(p.Dir),
		RawHex:    frameText(p.Mode, p.Raw),
		Summary:   summary,
		ErrText:   errText,
	}
}

func (ws *Workspace) openDiagnosticWorkbench() {
	w := ws.current()
	if w == nil {
		dialog.ShowInformation("诊断工作台", "请先新建或选中一个读取窗口。", ws.win)
		return
	}
	session := ws.session
	d := w.def
	tracker := diag.NewChangeTracker(diag.ChangeTrackerOptions{})
	store := diag.NewSnapshotStore(2)
	var baseline, latest diag.PointSnapshot
	var rows []diag.SnapshotDiffRow
	var fault error
	var selected int
	if w.sel >= 0 {
		selected = w.valueFormat(w.sel).start
	}
	status := widget.NewLabel("")
	status.Wrapping = fyne.TextWrapWord
	report := widget.NewLabel("")
	report.Wrapping = fyne.TextWrapWord
	details := container.NewVScroll(report)
	details.SetMinSize(fyne.NewSize(300, 190))
	show := func(i int) {
		if i < 0 || i >= len(rows) {
			return
		}
		row := rows[i]
		if row.Right == nil {
			return
		}
		selected = int(row.Key.Offset) - int(d.Start)
		in := diag.PointDiagnosticInput{}
		if row.Left != nil {
			in.PrevRawRegs = row.Left.RawRegs
			in.PrevNumeric = row.Left.NumericValue
			in.HasPrevNum = row.Left.HasNumeric
		}
		var ex *modbus.ExceptionError
		if errors.As(fault, &ex) {
			in.ExceptionCode = uint8(ex.Code)
			in.HasException = true
		}
		if w.valueFormat(selected).kind == kindPoint {
			if p, ok := ws.points.Get(d.area(), row.Key.Offset); ok {
				if p.Min != nil {
					in.MinVal, in.HasMin = *p.Min, true
				}
				if p.Max != nil {
					in.MaxVal, in.HasMax = *p.Max, true
				}
			}
		}
		b := diag.BuildDiagnosticBundle(diag.BundleBuildInput{
			LinkHealth:    ws.sessionLinkHealth(),
			Point:         *row.Right,
			Tracker:       tracker,
			RuleInput:     in,
			ContextRadius: 5,
			Packets:       ws.diagnosticPacketProvider(),
			DualTrack:     ws.diagnosticDualTrackTimeline(latest.CreatedAt),
			GeneratedAt:   latest.CreatedAt,
		})
		report.SetText(b.FormatPromptContext())
		details.ScrollToTop()
	}
	list := widget.NewList(func() int { return len(rows) }, func() fyne.CanvasObject {
		l := widget.NewLabel("")
		l.Truncation = fyne.TextTruncateEllipsis
		return l
	}, func(i widget.ListItemID, obj fyne.CanvasObject) {
		r := rows[i]
		before, after := "—", "—"
		if r.Left != nil && r.Left.ScaledText != "" {
			before = r.Left.ScaledText
		}
		if r.Right != nil && r.Right.ScaledText != "" {
			after = r.Right.ScaledText
		}
		l := obj.(*widget.Label)
		l.Importance = widget.MediumImportance
		if r.Status == diag.DiffFaulted {
			l.Importance = widget.WarningImportance
		} else if r.Status != diag.DiffUnchanged {
			l.Importance = widget.HighImportance
		}
		l.SetText(fmt.Sprintf("%s %s   %s → %s", modbus.Reference(d.area(), r.Key.Offset), r.Key.Name, before, after))
	})
	list.OnSelected = show
	var last time.Time
	onlyChanges := widget.NewCheck("仅变化或异常", nil)
	search := widget.NewEntry()
	search.SetPlaceHolder("按地址或点名筛选")
	copyText := widget.NewButton("复制诊断文本（含原始值）", func() { ws.app.Clipboard().SetContent(report.Text) })
	export := widget.NewButton("导出对比 CSV", func() {
		data, err := diag.FormatSnapshotDiffCSV(rows, false)
		if err != nil {
			dialog.ShowError(err, ws.win)
			return
		}
		ws.saveDiagnosticFile("快照对比.csv", data)
	})
	var all []diag.SnapshotDiffRow
	filter := func() {
		query := strings.ToLower(strings.TrimSpace(search.Text))
		rows = rows[:0]
		index, count := 0, 0
		for _, r := range all {
			if r.Status != diag.DiffUnchanged {
				count++
			}
			if query != "" && !strings.Contains(strings.ToLower(r.Key.Name), query) && !strings.Contains(modbus.Reference(d.area(), r.Key.Offset), query) {
				continue
			}
			if int(r.Key.Offset) == int(d.Start)+selected {
				index = len(rows)
			}
			rows = append(rows, r)
		}
		stamp := "暂无"
		if !last.IsZero() {
			stamp = last.Format("15:04:05.000")
		}
		status.SetText(fmt.Sprintf("站号 %d · FC%02d · 基准 %s → 当前 %s · 变化或异常 %d/%d · 显示 %d 行\n最后成功读取 %s · 导出当前筛选结果，关闭后清空快照", d.Slave, d.Function, baseline.CreatedAt.Format("15:04:05"), latest.CreatedAt.Format("15:04:05"), count, len(latest.Items), len(rows), stamp))
		list.UnselectAll()
		list.Refresh()
		if len(rows) == 0 {
			report.SetText("当前筛选条件下没有匹配点位。")
			copyText.Disable()
			export.Disable()
			return
		}
		copyText.Enable()
		export.Enable()
		list.Select(index)
	}
	refresh := func() {
		all = diag.DiffSnapshots(baseline, latest, diag.DiffOptions{OnlyChanged: onlyChanges.Checked, CompareHex: true})
		filter()
	}
	onlyChanges.OnChanged = func(bool) { refresh() }
	search.OnChanged = func(string) { filter() }
	capture := func(reset bool) {
		if session != ws.session || !slices.Contains(ws.windows, w) ||
			w.def.Slave != d.Slave || w.def.Function != d.Function || w.def.Start != d.Start || w.def.Qty != d.Qty {
			dialog.ShowInformation("诊断工作台", "连接、窗口或读取范围已更换，请重新打开诊断工作台。", ws.win)
			return
		}
		items, stamp, err := w.diagnosticItems()
		last, fault = stamp, err
		now := time.Now()
		for _, item := range items {
			tracker.Observe(diag.PointSample{Key: item.Key, RawRegs: item.RawRegs, ScaledText: item.ScaledText, NumericValue: item.NumericValue, HasNumeric: item.HasNumeric, Quality: item.Quality, ObservedAt: now})
		}
		latest = store.Capture("当前", diag.SnapshotSourceManual, items, now)
		if reset {
			baseline = latest
		}
		refresh()
	}
	buttons := container.NewHBox(widget.NewButton("采样对比", func() { capture(false) }), widget.NewButton("重设基准", func() { capture(true) }), export, copyText)
	header := container.NewVBox(status, container.NewBorder(nil, nil, nil, onlyChanges, search))
	split := container.NewHSplit(list, details)
	split.Offset = 0.39
	capture(true)
	dlg := dialog.NewCustom("诊断工作台", "关闭", container.NewBorder(header, buttons, nil, nil, split), ws.win)
	dlg.Resize(fyne.NewSize(800, 480))
	dlg.Show()
}

func diagAreaName(area modbus.Area) string {
	return map[modbus.Area]string{
		modbus.AreaHoldingRegisters: "holding",
		modbus.AreaInputRegisters:   "input",
		modbus.AreaCoils:            "coil",
		modbus.AreaDiscreteInputs:   "discrete",
	}[area]
}

func isDarkTheme(app fyne.App) bool {
	return app != nil && app.Settings().ThemeVariant() == theme.VariantDark
}

func (ws *Workspace) newDiagnosticWorkbenchPanel() *DiagnosticWorkbenchPanel {
	return NewDiagnosticWorkbenchPanel(
		ws.diagStore,
		func(label string) diag.PointSnapshot {
			w := ws.current()
			if w == nil {
				return diag.PointSnapshot{}
			}
			items, _, _ := w.diagnosticItems()
			return ws.diagStore.Capture(label, diag.SnapshotSourceManual, items, time.Now())
		},
		func(row diag.SnapshotDiffRow) {
			if row.Right == nil || ws.diagPanel == nil {
				return
			}
			bundle := ws.buildDiagnosticBundle(ws.current(), row.Left, *row.Right, nil, time.Now())
			ws.diagPanel.SetBundle(bundle)
		},
		func(data []byte) {
			ws.saveDiagnosticFile("快照对比.csv", data)
		},
		func(_ diag.DiagnosticBundle, formattedContext string) {
			if strings.TrimSpace(formattedContext) != "" {
				ws.app.Clipboard().SetContent(formattedContext)
			}
			ws.openAITarget(aiTarget{read: ws.current()})
		},
		func(formattedContext string) {
			ws.app.Clipboard().SetContent(formattedContext)
		},
	)
}

func (ws *Workspace) buildDiagnosticBundle(w *readWindow, prev *diag.SnapshotItem, curr diag.SnapshotItem, fault error, at time.Time) diag.DiagnosticBundle {
	in := diag.PointDiagnosticInput{
		CurrNumeric: curr.NumericValue,
		HasCurrNum:  curr.HasNumeric,
	}
	if prev != nil {
		in.PrevRawRegs = prev.RawRegs
		in.PrevNumeric = prev.NumericValue
		in.HasPrevNum = prev.HasNumeric
	}
	var ex *modbus.ExceptionError
	if errors.As(fault, &ex) {
		in.ExceptionCode = uint8(ex.Code)
		in.HasException = true
	}
	if w != nil {
		d := w.def
		if p, ok := ws.points.Get(d.area(), curr.Key.Offset); ok {
			if p.Min != nil {
				in.MinVal, in.HasMin = *p.Min, true
			}
			if p.Max != nil {
				in.MaxVal, in.HasMax = *p.Max, true
			}
		}
	}
	var tracker *diag.ChangeTracker
	if ws.highlight != nil {
		tracker = ws.highlight.Tracker()
	}
	return diag.BuildDiagnosticBundle(diag.BundleBuildInput{
		LinkHealth:    ws.sessionLinkHealth(),
		Point:         curr,
		Tracker:       tracker,
		RuleInput:     in,
		ContextRadius: 5,
		Packets:       ws.diagnosticPacketProvider(),
		DualTrack:     ws.diagnosticDualTrackTimeline(at),
		GeneratedAt:   at,
	})
}

func (ws *Workspace) syncDiagnosticPanelActive() {
	if ws.diagPanel == nil {
		return
	}
	active := ws.detailsSplit != nil && ws.detailsSplit.Visible() && ws.tabs != nil && ws.tabs.Selected() == ws.diagTab
	ws.diagPanel.SetActive(active)
}

func (ws *Workspace) syncDiagnosticWorkbenchSelection(w *readWindow) {
	if ws.diagPanel == nil || w == nil || ws.detailsSplit == nil || !ws.detailsSplit.Visible() || ws.tabs == nil || ws.tabs.Selected() != ws.diagTab {
		return
	}
	items, _, fault := w.diagnosticItems()
	if len(items) == 0 {
		return
	}
	target := items[0]
	if w.sel >= 0 {
		wantOff := w.def.Start + uint16(w.align(w.sel))
		for _, item := range items {
			if item.Key.Offset == wantOff {
				target = item
				break
			}
		}
	}
	ws.diagPanel.SetBundle(ws.buildDiagnosticBundle(w, nil, target, fault, time.Now()))
}

func (ws *Workspace) refreshVisibleTables() {
	if ws.closed || ws.trayHidden {
		return
	}
	if ws.mdi != nil && ws.mdi.maxed {
		if w := ws.current(); w != nil {
			w.table.Refresh()
		}
		return
	}
	for _, w := range ws.windows {
		if w.inner.Visible() {
			w.table.Refresh()
		}
	}
}

func (ws *Workspace) sessionLinkHealth() *diag.LinkHealthReport {
	if ws.session == nil {
		return nil
	}
	h := ws.session.quality.profiler.Snapshot()
	if len(h.Profiles) == 0 && h.Late == 0 && h.Unexpected == 0 {
		return nil
	}
	return &h
}
