package ui

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"modbus-ai-studio/internal/modbus"
	"modbus-ai-studio/internal/transport"
)

const maxTraffic = 5000

const (
	filterAll    = "全部"
	filterErrors = "仅错误"
	filterTX     = "仅发送"
	filterRX     = "仅接收"
)

// trafficPanel 是 Modbus Poll 式通信报文窗口：Tx:000001-01 03 …。收发回调只把记录放进 pending，
// 由工作区每 100 ms 合并刷新一次，报文再多界面也不会卡。选中一行会自动暂停，方便对照解析。
type trafficPanel struct {
	ws     *Workspace
	parent fyne.Window

	mu           sync.Mutex
	pending      []modbus.Packet
	pendingTotal int // 包括界面刷新前因缓冲上限而移出的报文。

	searchCache []string
	results map[trafficRequestKey]modbus.Packet // retained terminal results, UI thread only
	criteria    packetCriteria
	selected    *modbus.Packet
	all         []modbus.Packet // 以下只在 UI 线程读写
	held        []modbus.Packet // 暂停期间到达的记录，继续时并入
	view        []int           // all 中通过筛选的下标
	total       int
	paused      bool

	liveClass       *bool // non-nil for a fixed live packet tab; history keeps its selector
	category        *widget.RadioGroup
	categoryChanged func()
	filter          *widget.Select
	search          *widget.Entry
	resetBtn        *widget.Button
	showTS          *widget.Check
	list            *widget.List
	count           *widget.Label
	empty           *widget.Label
	pauseBtn        *widget.Button
	title           *widget.Label
	root            fyne.CanvasObject
	onSelect        func(modbus.Packet) // 选中一行时调用，默认交给主窗口的解析面板
	onUnselect      func()              // 筛选或清空时，同步清除对应解析面板中的旧报文。
}

func newTrafficPanel(ws *Workspace) *trafficPanel {
	t := &trafficPanel{ws: ws, parent: ws.win}
	t.list = widget.NewList(
		func() int { return len(t.view) },
		func() fyne.CanvasObject {
			l := widget.NewLabelWithStyle("", fyne.TextAlignLeading, fyne.TextStyle{Monospace: true})
			l.Truncation = fyne.TextTruncateEllipsis
			return l
		},
		func(i widget.ListItemID, o fyne.CanvasObject) {
			l := o.(*widget.Label)
			if i >= len(t.view) {
				l.SetText("")
				return
			}
			text, imp := t.line(t.all[t.view[i]], t.showTS.Checked)
			l.Importance = imp
			l.SetText(text)
		},
	)
	t.list.OnSelected = func(i widget.ListItemID) {
		if i < 0 || i >= len(t.view) {
			return
		}
		if !t.paused && t.pauseBtn.Visible() {
			t.setPaused(true)
		}
		p := t.all[t.view[i]]
		t.selected = &p
		t.onSelect(p)
	}
	t.onSelect = func(p modbus.Packet) { ws.inspect.showPacket(p) }
	t.onUnselect = func() {
		if ws.inspect.title.Text == "报文解析" && (t.liveClass == nil || ws.activeTraffic() == t) {
			ws.inspect.clear()
		}
	}
	t.list.OnUnselected = func(widget.ListItemID) { t.selected = nil; t.onUnselect() }
	t.count = widget.NewLabel("显示 0 / 0 · 累计 0")
	t.count.Wrapping = fyne.TextWrapWord
	t.pauseBtn = widget.NewButtonWithIcon("暂停", theme.MediaPauseIcon(), func() { t.setPaused(!t.paused) })
	t.pauseBtn.Importance = widget.LowImportance
	t.showTS = widget.NewCheck("时间戳", func(bool) { t.list.Refresh() })
	t.showTS.SetChecked(true)
	t.filter = widget.NewSelect([]string{filterAll, filterErrors, filterTX, filterRX}, func(string) {
		t.list.UnselectAll()
		t.rebuild()
	})
	t.filter.SetSelected(filterAll)
	t.category = widget.NewRadioGroup([]string{"采集报文", "控制报文"}, func(string) {
		t.list.UnselectAll()
		if t.categoryChanged != nil {
			t.categoryChanged()
		} else {
			t.rebuild()
		}
	})
	t.category.Horizontal = true
	t.category.Required = true
	t.category.SetSelected("采集报文")
	t.search = widget.NewEntry()
	t.search.SetPlaceHolder("查找字节")
	t.search.OnChanged = func(string) {
		t.list.UnselectAll()
		t.rebuild()
	}
	btn := func(label string, icon fyne.Resource, fn func()) *widget.Button {
		b := widget.NewButtonWithIcon(label, icon, fn)
		b.Importance = widget.LowImportance
		return b
	}
	t.title = widget.NewLabelWithStyle("通信报文", fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	t.resetBtn = btn("清除筛选", theme.ViewRefreshIcon(), func() {
		t.filter.SetSelected(filterAll)
		t.search.SetText("")
		t.criteria = packetCriteria{}
		t.rebuild()
	})
	t.resetBtn.Disable()
	// Actions, filters and counts share one wrapping row, so the header takes as
	// few rows as the width allows and the reading area above keeps the space.
	// The count goes last: when buffering lengthens it, it wraps instead of
	// pushing the pause/copy/save actions out of view.
	controls := container.New(flowLayout{}, t.title, t.category, t.pauseBtn,
		btn("清空", theme.DeleteIcon(), t.clear), btn("复制", theme.ContentCopyIcon(), t.copy), btn("保存", theme.DocumentSaveIcon(), t.save),
		btn("", theme.SearchIcon(), t.editCriteria), btn("", theme.NavigateBackIcon(), t.jumpRequest),
		t.showTS, fixed(96, t.filter), fixed(140, t.search), t.resetBtn, t.count)
	t.empty = widget.NewLabel("暂无报文记录，收发记录会显示在这里。")
	t.empty.Alignment = fyne.TextAlignCenter
	t.empty.Wrapping = fyne.TextWrapWord
	head := container.New(toolbarLayout{}, controls)
	body := container.NewStack(packetCompact(t.list, ws.packetFontSize), container.New(centerTextLayout{}, t.empty))
	t.root = container.New(panelLayout{header: head, wrapped: true}, head, body)
	return t
}

func (t *trafficPanel) setLiveClass(control bool) {
	t.liveClass = &control
	t.category.Hide()
	t.rebuild()
}

type trafficRequestKey struct {
	connection string
	id uint64
}

// A TX row can refer to a measured response time only when a terminal result
// belongs to the same exchange. Never infer RTT from wall-clock timestamps,
// unmatched frames, ambiguous late data, or legacy records without identity.
func (t *trafficPanel) rebuildResults() {
	clear(t.results)
	for _, p := range t.all {
		if p.Dir != modbus.DirRX || p.ConnectionID == "" || p.RequestID == 0 {
			continue
		}
		switch p.Status {
		case modbus.StatusSuccess, modbus.StatusException, modbus.StatusNonstandard,
			modbus.StatusTimeout, modbus.StatusCancelled, modbus.StatusConnectionError:
			if t.results == nil {
				t.results = make(map[trafficRequestKey]modbus.Packet)
			}
			t.results[trafficRequestKey{p.ConnectionID, p.RequestID}] = p
		}
	}
}

func (t *trafficPanel) line(p modbus.Packet, ts bool) (string, widget.Importance) {
	line, imp := trafficLine(p, ts)
	if p.Dir != modbus.DirTX {
		return line, imp
	}
	label := "未见结果"
	switch {
	case p.Status == modbus.StatusConnectionError:
		label = "发送失败"
	case p.Status == modbus.StatusSent && p.Slave == 0 &&
		(p.Mode == modbus.ModeRTU || p.Mode == modbus.ModeRTUOverTCP ||
			p.Mode == modbus.ModeASCII || p.Mode == modbus.ModeASCIIOverTCP):
		label = "广播无应答"
	default:
		r, ok := t.results[trafficRequestKey{p.ConnectionID, p.RequestID}]
		if ok && p.ConnectionID != "" && p.RequestID != 0 &&
			r.Mode == p.Mode && r.Slave == p.Slave && r.Function == p.Function &&
			r.Address == p.Address && r.Count == p.Count {
			switch r.Status {
			case modbus.StatusTimeout:
				label = timeoutTimingLabel(r)
				imp = widget.DangerImportance
			case modbus.StatusCancelled:
				label = "已取消"
			case modbus.StatusConnectionError:
				label = "连接错误"
			default:
				label = "响应耗时未知"
				if r.RTT > 0 {
					label = "对应响应 " + formatRTT(r.RTT)
				}
				if r.Status == modbus.StatusException {
					label += " · 异常"
				} else if r.Status == modbus.StatusNonstandard {
					label += " · 非标准"
				}
			}
		}
	}
	prefix := fmt.Sprintf("Tx:%06d", p.RequestID)
	return strings.Replace(line, prefix+"-", prefix+" ["+label+"]-", 1), imp
}

// timeoutTimingLabel never substitutes the configured limit for measured time.
func timeoutTimingLabel(p modbus.Packet) string {
	label := "超时 · 耗时未知"
	if p.RTT > 0 {
		label = "超时 " + formatRTT(p.RTT)
	}
	if p.ResponseTimeout > 0 {
		label += "（限时 " + formatRTT(p.ResponseTimeout) + "）"
	}
	return label
}

// trafficLine 把一条记录排成 Modbus Poll 的格式，出错时附上原因。
func trafficLine(p modbus.Packet, ts bool) (string, widget.Importance) {
	tag, imp := "Rx", widget.MediumImportance
	if p.Dir == modbus.DirTX {
		tag, imp = "Tx", widget.HighImportance
	}
	data := frameText(p.Mode, p.Raw)
	if p.Raw == nil {
		data = "（无数据）"
	}
	text := fmt.Sprintf("%s:%06d", tag, p.RequestID)
	if p.Dir == modbus.DirRX && p.Status == modbus.StatusLate && p.RequestID == 0 {
		text = "Rx:未关联"
	}
	if p.Dir == modbus.DirRX && p.Status == modbus.StatusTimeout {
		text += " [" + timeoutTimingLabel(p) + "]"
	} else if p.Dir == modbus.DirRX && p.RTT > 0 {
		label := "响应"
		switch p.Status {
		case modbus.StatusCRCError:
			label = "收帧（归属未确认）"
		case modbus.StatusLate:
			label = "原请求"
		}
		text += " [" + label + " " + formatRTT(p.RTT) + "]"
	} else if p.Dir == modbus.DirRX && len(p.Raw) > 0 {
		text += " [耗时未知]"
	}
	text += "-" + data
	if s, ok := statusText[p.Status]; ok {
		if p.Status == modbus.StatusTimeout {
			s = "响应超时"
		}
		if p.Status == modbus.StatusCRCError && p.Mode.IsASCII() {
			s = "LRC 错误，已丢弃"
		}
		if l := transport.CloseKindOf(p.Err).Label(); p.Status == modbus.StatusConnectionError && l != "" {
			s += "：" + l // 连接是怎么断的：FIN、RST、重传超时
		}
		if errors.As(p.Err, new(*modbus.ForeignError)) {
			s = "非本连接的响应，已丢弃"
		}
		if p.Status == modbus.StatusLate && p.Err != nil {
			s += "（" + p.Err.Error() + "）" // 回的是哪条请求、晚了多久；历史报文里是存下的文字
		}
		text += "   ← " + s
		imp = widget.DangerImportance
		if p.Status == modbus.StatusLate || p.Status == modbus.StatusUnexpected {
			imp = widget.WarningImportance
		}
	}
	if ts {
		text = p.Time.Format("15:04:05.000") + "  " + text
	}
	return text, imp
}

func isError(p modbus.Packet) bool {
	_, ok := statusText[p.Status]
	return ok
}

// push 可以在任意 goroutine 调用。
func (t *trafficPanel) push(p modbus.Packet) {
	if t.liveClass != nil && p.IsControl() != *t.liveClass {
		return
	}
	t.mu.Lock()
	t.pendingTotal++
	t.pending = append(t.pending, p)
	if len(t.pending) > maxTraffic {
		t.pending = t.pending[len(t.pending)-maxTraffic:]
	}
	t.mu.Unlock()
}

func retainNewest(dst, incoming []modbus.Packet) []modbus.Packet {
	if len(incoming) >= maxTraffic {
		dst = dst[:0]
		incoming = incoming[len(incoming)-maxTraffic:]
	} else if drop := len(dst) + len(incoming) - maxTraffic; drop > 0 {
		copy(dst, dst[drop:])
		clear(dst[len(dst)-drop:])
		dst = dst[:len(dst)-drop]
	}
	return append(dst, incoming...)
}

// flush 把 pending 并入列表，只在 UI 线程调用。
func (t *trafficPanel) flush() {
	t.mu.Lock()
	batch := t.pending
	total := t.pendingTotal
	t.pending = nil
	t.pendingTotal = 0
	t.mu.Unlock()
	if len(batch) == 0 {
		return
	}
	t.total += total
	if t.paused {
		t.held = retainNewest(t.held, batch)
		t.updateCount()
		return
	}
	t.appendPackets(batch)
	t.rebuild()
	t.list.ScrollToBottom()
}

func (t *trafficPanel) updateCount() {
	previousSize := t.count.MinSize()
	text := fmt.Sprintf("显示 %d / %d · 累计 %d", len(t.view), len(t.all), t.total)
	if t.paused {
		text += fmt.Sprintf(" · 已暂停，待显示 %d", len(t.held))
	}
	t.count.SetText(text)
	t.updateEmpty()
	// Wrapped counters may need another line when buffering grows.
	if t.root != nil && t.count.MinSize() != previousSize {
		t.root.Refresh()
	}
}

func (t *trafficPanel) updateEmpty() {
	if t.empty == nil {
		return
	}
	if len(t.view) > 0 {
		t.empty.Hide()
		return
	}
	text := "暂无报文记录，收发记录会显示在这里。"
	if t.paused {
		text = "报文显示已暂停，点击“继续”显示缓冲中的记录。"
	} else if t.filter.Selected != filterAll || strings.TrimSpace(t.search.Text) != "" || t.criteria.active() {
		text = "没有匹配的报文，调整筛选条件或点击“清除筛选”。"
	}
	t.empty.SetText(text)
	t.empty.Show()
}

// rebuild 按筛选条件重建可见行。“仅错误”同时保留出错请求的 Tx 行，方便对照。
func (t *trafficPanel) rebuild() {
	if t.filter == nil || t.search == nil {
		return
	}
	t.rebuildResults()
	errOnly := t.filter.Selected == filterErrors
	query := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(t.search.Text), " ", ""))
	type requestKey struct {
		connection string
		id         uint64
	}
	bad := map[requestKey]bool{}
	if errOnly {
		for _, p := range t.all {
			if isError(p) {
				bad[requestKey{p.ConnectionID, p.RequestID}] = true
			}
		}
	}
	if len(t.searchCache) != len(t.all) {
		t.searchCache = packetSearchTexts(t.all)
	}
	t.view = t.view[:0]
	for i, p := range t.all {
		if (t.liveClass != nil && p.IsControl() != *t.liveClass) ||
			(t.liveClass == nil && t.category != nil && t.category.Visible() && (t.category.Selected == "控制报文") != p.IsControl()) {
			continue
		}
		if t.filter.Selected == filterTX && p.Dir != modbus.DirTX || t.filter.Selected == filterRX && p.Dir != modbus.DirRX {
			continue
		}
		if errOnly && !bad[requestKey{p.ConnectionID, p.RequestID}] {
			continue
		}
		if !t.criteria.matches(p) {
			continue
		}
		if query != "" && !strings.Contains(t.searchCache[i], query) {
			continue
		}
		t.view = append(t.view, i)
	}
	t.updateCount()
	if t.resetBtn != nil {
		if t.filter.Selected != filterAll || strings.TrimSpace(t.search.Text) != "" || t.criteria.active() {
			t.resetBtn.Enable()
		} else {
			t.resetBtn.Disable()
		}
	}
	t.list.Refresh()
}

func (t *trafficPanel) setPaused(p bool) {
	t.paused = p
	if p {
		t.pauseBtn.Importance = widget.HighImportance
		t.pauseBtn.SetText("继续")
		t.pauseBtn.SetIcon(theme.MediaPlayIcon())
		t.updateCount()
		return
	}
	t.pauseBtn.Importance = widget.LowImportance
	t.pauseBtn.SetText("暂停")
	t.pauseBtn.SetIcon(theme.MediaPauseIcon())
	t.appendPackets(t.held)
	t.held = nil
	t.list.UnselectAll()
	t.rebuild()
	t.list.ScrollToBottom()
}

// setPackets 显示一批已有的记录（历史报文），替换原来的内容。
func (t *trafficPanel) setPackets(ps []modbus.Packet) {
	t.list.UnselectAll()
	t.all, t.held, t.total = append([]modbus.Packet(nil), ps[max(0, len(ps)-maxTraffic):]...), nil, len(ps)
	t.searchCache = packetSearchTexts(t.all)
	t.rebuild()
	t.list.ScrollToBottom()
}

func (t *trafficPanel) clear() {
	t.mu.Lock()
	t.pending = nil
	t.pendingTotal = 0
	t.mu.Unlock()
	t.all, t.held, t.view, t.total = nil, nil, nil, 0
	t.searchCache = nil
	t.results = nil
	t.list.UnselectAll()
	t.updateCount()
	t.list.Refresh()
}

// text 返回当前可见的全部行（带时间戳），用于复制和保存。
func (t *trafficPanel) text() string {
	var b strings.Builder
	for _, i := range t.view {
		line, _ := t.line(t.all[i], true)
		b.WriteString(line + "\n")
	}
	return b.String()
}

func (t *trafficPanel) copy() {
	t.ws.app.Clipboard().SetContent(t.text())
}

// save 在界面线程取好可见报文的文字，写盘在后台进行，磁盘或网络盘慢时界面不卡。
func (t *trafficPanel) save() {
	d := dialog.NewFileSave(func(wc fyne.URIWriteCloser, err error) {
		if err != nil || wc == nil {
			return
		}
		data := []byte(t.text())
		t.ws.fileTask(t.ws.win, "保存报文", "正在保存报文："+wc.URI().Name(), func(ctx context.Context) (func(), error) {
			return nil, writeAll(ctx, wc, data)
		})
	}, t.ws.win)
	d.SetFileName("modbus-traffic-" + time.Now().Format("20060102-150405") + ".txt")
	d.Show()
}

var statusText = map[modbus.Status]string{
	modbus.StatusTimeout:         "超时",
	modbus.StatusException:       "异常",
	modbus.StatusNonstandard:     "非标准响应",
	modbus.StatusCRCError:        "CRC 错误，已丢弃",
	modbus.StatusLate:            "晚到响应，已丢弃",
	modbus.StatusUnexpected:      "不匹配，已丢弃",
	modbus.StatusCancelled:       "已取消",
	modbus.StatusConnectionError: "连接错误",
	modbus.StatusParseError:      "格式错误，已丢弃",
}

// packetCriteria is shared by live, history and anomaly panels. Empty fields are unrestricted.
type packetCriteria struct {
	slave, function          *uint64
	startAddress, endAddress *uint64
	from, to                 time.Time
}

func (c packetCriteria) active() bool {
	return c.slave != nil || c.function != nil || c.startAddress != nil || c.endAddress != nil || !c.from.IsZero() || !c.to.IsZero()
}
func (c packetCriteria) matches(p modbus.Packet) bool {
	if c.slave != nil && uint64(p.Slave) != *c.slave || c.function != nil && uint64(p.Function) != *c.function {
		return false
	}
	end := uint64(p.Address)
	if p.Count > 0 {
		end += uint64(p.Count) - 1
	}
	if c.startAddress != nil && end < *c.startAddress || c.endAddress != nil && uint64(p.Address) > *c.endAddress {
		return false
	}
	return (c.from.IsZero() || !p.Time.Before(c.from)) && (c.to.IsZero() || !p.Time.After(c.to))
}
func packetSearchTexts(ps []modbus.Packet) []string {
	out := make([]string, len(ps))
	for i, p := range ps {
		out[i] = strings.ToUpper(strings.ReplaceAll(frameText(p.Mode, p.Raw), " ", ""))
	}
	return out
}
func (t *trafficPanel) appendPackets(ps []modbus.Packet) {
	if len(t.searchCache) != len(t.all) {
		t.searchCache = packetSearchTexts(t.all)
	}
	if len(ps) >= maxTraffic {
		ps = ps[len(ps)-maxTraffic:]
		t.searchCache = t.searchCache[:0]
	} else if drop := len(t.searchCache) + len(ps) - maxTraffic; drop > 0 {
		copy(t.searchCache, t.searchCache[drop:])
		clear(t.searchCache[len(t.searchCache)-drop:])
		t.searchCache = t.searchCache[:len(t.searchCache)-drop]
	}
	for _, p := range ps {
		t.searchCache = append(t.searchCache, strings.ToUpper(strings.ReplaceAll(frameText(p.Mode, p.Raw), " ", "")))
	}
	t.all = retainNewest(t.all, ps)
}
func (t *trafficPanel) jumpRequest() {
	if t.selected == nil {
		dialog.ShowInformation("跳转请求", "请先选择一条报文。", t.parent)
		return
	}
	p := *t.selected
	for i := range t.all {
		q := t.all[i]
		if q.Dir == modbus.DirTX && q.ConnectionID == p.ConnectionID && q.RequestID == p.RequestID {
			t.filter.SetSelected(filterAll)
			t.search.SetText("")
			t.criteria = packetCriteria{}
			t.rebuild()
			for row, index := range t.view {
				if index == i {
					t.list.Select(row)
					t.list.ScrollTo(row)
					return
				}
			}
			return
		}
	}
	dialog.ShowInformation("跳转请求", "当前列表中没有配对的请求，可能已超出保留范围。", t.parent)
}
func (t *trafficPanel) editCriteria() {
	fields := make([]*widget.Entry, 6)
	labels := []string{"站号 (0–255)", "功能码 (0–255)", "地址起点 (0–65535)", "地址终点 (0–65535)", "开始时间 (YYYY-MM-DD HH:MM:SS)", "结束时间 (YYYY-MM-DD HH:MM:SS)"}
	values := []*uint64{t.criteria.slave, t.criteria.function, t.criteria.startAddress, t.criteria.endAddress}
	items := make([]*widget.FormItem, 6)
	for i := range fields {
		fields[i] = widget.NewEntry()
		if i < 4 && values[i] != nil {
			fields[i].SetText(strconv.FormatUint(*values[i], 10))
		}
		items[i] = widget.NewFormItem(labels[i], fields[i])
	}
	const layout = "2006-01-02 15:04:05"
	if !t.criteria.from.IsZero() {
		fields[4].SetText(t.criteria.from.Format(layout))
	}
	if !t.criteria.to.IsZero() {
		fields[5].SetText(t.criteria.to.Format(layout))
	}
	var d dialog.Dialog
	d = dialog.NewForm("高级筛选", "应用", "取消", items, func(ok bool) {
		if !ok {
			return
		}
		var c packetCriteria
		ptrs := []**uint64{&c.slave, &c.function, &c.startAddress, &c.endAddress}
		for i := 0; i < 4; i++ {
			x := strings.TrimSpace(fields[i].Text)
			if x == "" {
				continue
			}
			bits := 16
			if i < 2 {
				bits = 8
			}
			n, err := strconv.ParseUint(x, 0, bits)
			if err != nil {
				dialog.ShowError(fmt.Errorf("%s：请输入有效数字", labels[i]), t.parent)
				return
			}
			*ptrs[i] = &n
		}
		if c.startAddress != nil && c.endAddress != nil && *c.startAddress > *c.endAddress {
			dialog.ShowError(fmt.Errorf("地址起点不能大于终点"), t.parent)
			return
		}
		times := []*time.Time{&c.from, &c.to}
		for i := 0; i < 2; i++ {
			x := strings.TrimSpace(fields[i+4].Text)
			if x == "" {
				continue
			}
			v, err := time.ParseInLocation(layout, x, time.Local)
			if err != nil {
				dialog.ShowError(fmt.Errorf("%s：时间格式不正确", labels[i+4]), t.parent)
				return
			}
			*times[i] = v
		}
		if !c.from.IsZero() && !c.to.IsZero() && c.from.After(c.to) {
			dialog.ShowError(fmt.Errorf("开始时间不能晚于结束时间"), t.parent)
			return
		}
		t.criteria = c
		t.list.UnselectAll()
		t.rebuild()
	}, t.parent)
	d.Show()
}
