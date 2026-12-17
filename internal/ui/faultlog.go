package ui

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"modbus-ai-studio/internal/modbus"
	"modbus-ai-studio/internal/recorder"
	"modbus-ai-studio/internal/transport"
)

// 日志：连接失败、读取失败与恢复、断开、重连。每条带原因分析和出错时抓到的原始报文（逐字段解析），
// 显示在主窗口的“日志”页，同时存进报文库的 events 表。同一个读取窗口连续出同一种错误只记第一次，
// 恢复正常时再记一条，每秒一次的轮询不会把日志刷满。

const maxLog = 1000

var logKindName = map[string]string{
	recorder.EventConnectFail: "连接失败",
	recorder.EventReadFail:    "读取失败",
	recorder.EventReadOK:      "恢复正常",
	recorder.EventDisconnect:  "连接断开",
	recorder.EventReconnect:   "重连成功",
	recorder.EventConnect:     "连接建立",
}

// recentPackets 是读取失败、连接断开的日志里附带的最近收发条数（同一条连接）。
const recentPackets = 12

// logEntry 是一条日志。rows 是选中时解析面板显示的内容；从报文库读回的记录没有 rows，按 Analysis 文字显示。
type logEntry struct {
	recorder.Event
	rows    []decodeRow
	mode    modbus.Mode
	tx, res *modbus.Packet // in-memory structured evidence; historical entries decode stored frames
}

// newLogEntry 生成一条日志：cause 是原因分析（每行一段），tx、res 是抓到的请求和结果，没有时 Raw 为空。
// Analysis 存进报文库，内容与解析面板看到的一样。
func newLogEntry(kind string, window int, detail string, cause []string, tx, res modbus.Packet, pts pointTable) logEntry {
	var rows []decodeRow
	for _, c := range cause {
		rows = append(rows, decodeRow{Meaning: c})
	}
	if tx.Raw != nil {
		rows = append(rows, decodeRow{}, decodeRow{Meaning: "发送的请求：" + frameText(tx.Mode, tx.Raw)})
		rows = append(rows, describePacket(tx, pts)...)
		rows = append(rows, decodeRow{})
		if res.Raw != nil {
			rows = append(rows, decodeRow{Meaning: "收到的响应：" + frameText(res.Mode, res.Raw)})
		} else {
			rows = append(rows, decodeRow{Meaning: "收到的响应：没有"})
		}
		rows = append(rows, describePacket(res, pts)...)
	}
	e := logEntry{Event: recorder.Event{Time: time.Now(), Kind: kind, Window: window, Detail: detail,
		Analysis: rowsText(rows), TX: tx.Raw, RX: res.Raw}, rows: rows, mode: tx.Mode}
	if e.mode == "" {
		e.mode = res.Mode
	}
	if tx.Dir != "" || len(tx.Raw) > 0 {
		e.tx = cloneAIPacket(&tx)
	}
	if res.Status != "" || res.Dir != "" || len(res.Raw) > 0 {
		e.res = cloneAIPacket(&res)
	}
	return e
}

// withRecent 在日志后面附上出错前这条连接上最近的收发，像抓包一样看清失败或断开前后发生了什么，
// 连接错误那一行写明是 FIN、RST 还是重传超时。
func (e logEntry) withRecent(ps []modbus.Packet) logEntry {
	if len(ps) == 0 {
		return e
	}
	e.rows = append(e.rows, decodeRow{}, decodeRow{Meaning: fmt.Sprintf("出错前这条连接上最近 %d 条收发：", len(ps))})
	for _, p := range ps {
		line, _ := trafficLine(p, true)
		e.rows = append(e.rows, decodeRow{Meaning: line})
	}
	e.Analysis = rowsText(e.rows)
	return e
}

func (e logEntry) kindLabel() string {
	if name := logKindName[e.Kind]; name != "" {
		return name
	}
	if e.Kind != "" {
		return e.Kind
	}
	return "未知事件"
}

func (e logEntry) severity() (string, widget.Importance) {
	switch e.Kind {
	case recorder.EventConnectFail, recorder.EventReadFail:
		return "ERROR", widget.DangerImportance
	case recorder.EventDisconnect:
		return "WARN", widget.WarningImportance
	case recorder.EventReadOK, recorder.EventReconnect:
		return "INFO", widget.SuccessImportance
	default:
		return "INFO", widget.MediumImportance
	}
}

func (e logEntry) line() (string, widget.Importance) {
	level, imp := e.severity()
	return fmt.Sprintf("%s  %-5s  %s  %s", e.Time.Format("2006-01-02 15:04:05.000"), level, e.kindLabel(), e.Detail), imp
}

// A compact, aligned log row keeps timestamps and severity readable even
// when the details are long. Full text remains available in the inspector.
func newLogRow() *fyne.Container {
	timestamp := widget.NewLabelWithStyle("", fyne.TextAlignLeading, fyne.TextStyle{Monospace: true})
	level := widget.NewLabelWithStyle("", fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	kind := widget.NewLabelWithStyle("", fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	detail := widget.NewLabel("")
	for _, lb := range []*widget.Label{timestamp, level, kind, detail} {
		lb.Truncation = fyne.TextTruncateEllipsis
	}
	// Widths scale with the current theme rather than raw pixels.
	unit := theme.TextSize()
	return container.New(rowLayout{12 * unit, 5 * unit}, timestamp, level,
		container.New(rowLayout{7 * unit, 0}, kind, widget.NewLabel(""), detail))
}

func updateLogRow(row *fyne.Container, timestamp, level, kind, detail string, importance widget.Importance) {
	timeLabel := row.Objects[0].(*widget.Label)
	levelLabel := row.Objects[1].(*widget.Label)
	tail := row.Objects[2].(*fyne.Container)
	kindLabel := tail.Objects[0].(*widget.Label)
	detailLabel := tail.Objects[2].(*widget.Label)
	timeLabel.SetText(timestamp)
	levelLabel.Importance = importance
	levelLabel.SetText(level)
	levelLabel.Refresh()
	kindLabel.SetText(kind)
	detailLabel.SetText(detail)
}

// detail 是选中一条日志时解析面板的内容。
func (e logEntry) detail() []decodeRow {
	rows := []decodeRow{
		{Name: "时间", Meaning: e.Time.Format("2006-01-02 15:04:05.000")},
		{Name: "级别", Meaning: func() string { level, _ := e.severity(); return level }()},
		{Name: "类型", Meaning: e.kindLabel()},
		{Name: "结论", Meaning: e.Detail},
		{},
	}
	if e.rows != nil {
		return append(rows, e.rows...)
	}
	for _, l := range strings.Split(e.Analysis, "\n") {
		rows = append(rows, decodeRow{Meaning: l})
	}
	return rows
}

func (e logEntry) text() string {
	line, _ := e.line()
	return line + "\n" + e.Analysis
}

// faultLog 是日志列表。
type faultLog struct {
	entries            []logEntry // 只在 UI 线程读写
	base               int        // sequence of entries[0], so eviction need not reindex all visible rows
	visible            []int
	searchText         []string
	terms              []string
	level              *widget.Select
	query              *widget.Entry
	follow             *widget.Check
	copyBtn, exportBtn *widget.Button
	onClear            func()
	onExport           func([]logEntry)
	list               *widget.List
	count              *widget.Label
	root               fyne.CanvasObject
	onSelect           func(logEntry)
	onChange           func(n int) // 条数变化，用来更新页签标题
}

func newFaultLog(app fyne.App) *faultLog {
	l := &faultLog{}
	l.list = widget.NewList(func() int { return len(l.visible) }, func() fyne.CanvasObject { return newLogRow() }, func(i widget.ListItemID, o fyne.CanvasObject) {
		if i < 0 || i >= len(l.visible) {
			return
		}
		e := l.entries[l.visible[i]-l.base]
		level, imp := e.severity()
		updateLogRow(o.(*fyne.Container), e.Time.Format("15:04:05.000"), level, e.kindLabel(), e.Detail, imp)
	})
	l.list.OnSelected = func(i widget.ListItemID) {
		if i >= 0 && i < len(l.visible) && l.onSelect != nil {
			l.onSelect(l.entries[l.visible[i]-l.base])
		}
	}
	l.count = widget.NewLabel("0/0 条")
	l.level = widget.NewSelect([]string{"全部级别", "ERROR", "WARN", "INFO"}, nil)
	l.level.SetSelectedIndex(0)
	l.query = widget.NewEntry()
	l.query.SetPlaceHolder("搜索，如 站号:2 FC03 超时")
	l.follow = widget.NewCheck("跟随", func(on bool) {
		if on && len(l.visible) > 0 {
			l.list.ScrollToBottom()
		}
	})
	l.follow.SetChecked(true)
	l.copyBtn = widget.NewButton("复制结果", func() {
		var b strings.Builder
		for i, id := range l.visible {
			if i > 0 {
				b.WriteString("\n\n")
			}
			b.WriteString(l.entries[id-l.base].text())
		}
		if b.Len() > 0 {
			app.Clipboard().SetContent(b.String())
		}
	})
	l.exportBtn = widget.NewButton("导出 CSV", func() {
		if l.onExport == nil || len(l.visible) == 0 {
			return
		}
		es := make([]logEntry, len(l.visible))
		for i, id := range l.visible {
			es[i] = l.entries[id-l.base]
		}
		l.onExport(es)
	})
	l.copyBtn.Disable()
	l.exportBtn.Disable()
	l.level.OnChanged = func(string) { l.refilter() }
	l.query.OnChanged = func(s string) { l.terms = strings.Fields(strings.ToLower(s)); l.refilter() }
	reset := widget.NewButton("重置", func() { l.query.SetText(""); l.level.SetSelectedIndex(0) })
	clear := widget.NewButtonWithIcon("清空视图", theme.DeleteIcon(), func() { l.set(nil) })
	controls := container.New(flowLayout{}, l.level, fixed(185, l.query), reset, l.follow, l.copyBtn, l.exportBtn, clear, l.count)
	head := container.New(toolbarLayout{}, controls)
	l.root = container.New(panelLayout{header: head, wrapped: true}, head, compact(l.list))
	return l
}

func (l *faultLog) matches(i int) bool {
	e := l.entries[i]
	if level, _ := e.severity(); l.level.SelectedIndex() > 0 && l.level.Selected != level {
		return false
	}
	if len(l.terms) == 0 {
		return true
	}
	if l.searchText[i] == "" {
		text := strings.ToLower(e.text())
		// Persisted events retain the window summary even when tx is absent.
		var window, slave, fc int
		if n, _ := fmt.Sscanf(e.Detail, "窗口 %d · Slave %d · %02X ·", &window, &slave, &fc); n == 3 {
			text += fmt.Sprintf("\n站号:%d fc%02x ", slave, fc)
		} else if e.tx != nil {
			text += fmt.Sprintf("\n站号:%d fc%02x ", e.tx.Slave, e.tx.Function)
		}
		if e.Window > 0 {
			text += fmt.Sprintf("窗口:%d ", e.Window)
		}
		l.searchText[i] = text
	}
	for _, t := range l.terms {
		if strings.HasPrefix(t, "站号:") || strings.HasPrefix(t, "窗口:") {
			t += " "
		}
		if !strings.Contains(l.searchText[i], t) {
			return false
		}
	}
	return true
}

func (l *faultLog) unselect() {
	l.list.UnselectAll()
	if l.onClear != nil {
		l.onClear()
	}
}
func (l *faultLog) refilter() {
	l.unselect()
	l.visible = l.visible[:0]
	for i := range l.entries {
		if l.matches(i) {
			l.visible = append(l.visible, l.base+i)
		}
	}
	l.changed()
	if l.follow.Checked && len(l.visible) > 0 {
		l.list.ScrollToBottom()
	}
}

func (l *faultLog) add(e logEntry) {
	l.entries = append(l.entries, e)
	l.searchText = append(l.searchText, "")
	if drop := len(l.entries) - maxLog; drop > 0 {
		clear(l.entries[:drop])
		clear(l.searchText[:drop])
		l.entries = l.entries[drop:]
		l.searchText = l.searchText[drop:]
		l.base += drop
		if len(l.visible) > 0 && l.visible[0] < l.base {
			l.unselect()
			for len(l.visible) > 0 && l.visible[0] < l.base {
				l.visible = l.visible[1:]
			}
		}
	}
	match := l.matches(len(l.entries) - 1)
	if match {
		l.visible = append(l.visible, l.base+len(l.entries)-1)
	}
	l.changed()
	if match && l.follow.Checked {
		l.list.ScrollToBottom()
	}
}

func (l *faultLog) set(es []logEntry) {
	l.entries = es
	l.base = 0
	l.searchText = make([]string, len(es))
	l.refilter()
}
func (l *faultLog) changed() {
	l.count.SetText(fmt.Sprintf("%d/%d 条", len(l.visible), len(l.entries)))
	if len(l.visible) > 0 {
		l.copyBtn.Enable()
		l.exportBtn.Enable()
	} else {
		l.copyBtn.Disable()
		l.exportBtn.Disable()
	}
	l.list.Refresh()
	if l.onChange != nil {
		l.onChange(len(l.entries))
	}
}

// addLog 记一条日志：显示在“日志”页，同时存进报文库。session 是报文库里的会话，为 0 时只显示不存。
func (ws *Workspace) addLog(e logEntry, session int64) {
	ws.log.add(e)
	if r := currentRecorder(); r != nil && session != 0 {
		_ = r.Log(session, e.Event)
	}
}

// packetRing 保留最近的收发记录，出错时从里面取出这次请求的原始报文。
type packetRing struct {
	mu  sync.Mutex
	buf [64]modbus.Packet
	n   int
}

func (r *packetRing) push(p modbus.Packet) {
	r.mu.Lock()
	r.buf[r.n%len(r.buf)] = p
	r.n++
	r.mu.Unlock()
}

// exchange 从新到旧找第一条满足 match 的结果记录（响应、超时、校验错误等），返回它和对应的发送记录。
func (r *packetRing) exchange(match func(modbus.Packet) bool) (tx, res modbus.Packet, ok bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := r.n - 1; i >= 0 && i >= r.n-len(r.buf); i-- {
		p := r.buf[i%len(r.buf)]
		if !ok {
			if p.Dir != modbus.DirTX && p.Status != modbus.StatusLate && match(p) {
				res, ok = p, true
			}
			continue
		}
		if p.Dir == modbus.DirTX && p.RequestID == res.RequestID && p.ConnectionID == res.ConnectionID {
			return p, res, true
		}
	}
	return tx, res, ok
}

// recent 返回连接 conn 上最近的 n 条收发，从旧到新；conn 为空（没有对应连接）时返回空。
func (r *packetRing) recent(conn string, n int) []modbus.Packet {
	if conn == "" {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []modbus.Packet
	for i := r.n - 1; i >= 0 && i >= r.n-len(r.buf) && len(out) < n; i-- {
		if p := r.buf[i%len(r.buf)]; p.ConnectionID == conn {
			out = append(out, p)
		}
	}
	slices.Reverse(out)
	return out
}

func sameRequest(req modbus.Request) func(modbus.Packet) bool {
	return func(p modbus.Packet) bool {
		return p.Slave == req.Slave && p.Function == req.Function && p.Address == req.Address && int(p.Count) == req.Count()
	}
}

// faultKey 区分错误的种类：同一个读取窗口连续出同一种错误只记一条日志。
func faultKey(err error) string {
	if ex, ok := modbus.AsException(err); ok {
		return fmt.Sprintf("EXCEPTION %02X", byte(ex.Code))
	}
	for _, e := range []error{modbus.ErrTimeout, modbus.ErrCRC, modbus.ErrLRC} {
		if errors.Is(err, e) {
			return e.Error()
		}
	}
	return err.Error()
}

// windowText 说明是哪个读取窗口的哪条请求。
func windowText(no int, d readDef) string {
	return fmt.Sprintf("窗口 %d · Slave %d · %02X · %s", no, d.Slave, byte(d.Function), refSpan(d.area(), d.Start, d.Qty))
}

// diagnosisLines 把自动分析排成日志里的原因分析。
func diagnosisLines(dg diagnosis) []string {
	lines := []string{"分析：" + dg.Text}
	if dg.Hint != "" {
		lines = append(lines, dg.Hint)
	}
	if dg.Action != "" {
		lines = append(lines, "建议：读取窗口里可以一键“"+dg.Action+"”。")
	}
	return lines
}

// logReadFail 记一个读取窗口开始出错：自动分析的结论，加上这次请求的原始报文。
func (ws *Workspace) logReadFail(w *readWindow, d readDef, err error, tx, res modbus.Packet) {
	s := ws.session
	if s == nil || !slices.Contains(ws.windows, w) {
		return
	}
	dg := ws.diagnose(w, err)
	detail := windowText(w.no, d) + " · " + dg.Text
	lines := diagnosisLines(dg)
	if res.Status == modbus.StatusTimeout {
		detail += " · " + timeoutTimingLabel(res)
		if res.ConnectionID != "" && res.RequestID != 0 {
			lines = append(lines, fmt.Sprintf("本次请求：连接 %s，编号 %d。", res.ConnectionID, res.RequestID))
		}
	}
	e := newLogEntry(recorder.EventReadFail, w.no, detail, lines, tx, res, ws.points)
	ws.addLog(e.withRecent(ws.ring.recent(res.ConnectionID, recentPackets)), s.recID)
}

// logRecovered 记一个读取窗口恢复正常。
func (ws *Workspace) logRecovered(w *readWindow, d readDef, since time.Time, fails int) {
	s := ws.session
	if s == nil || !slices.Contains(ws.windows, w) {
		return
	}
	detail := windowText(w.no, d) + fmt.Sprintf(" · 恢复正常，出错 %d 次，持续 %s", fails, roundDur(time.Since(since)))
	ws.addLog(logEntry{Event: recorder.Event{Time: time.Now(), Kind: recorder.EventReadOK, Window: w.no, Detail: detail}, mode: s.mode}, s.recID)
}

// connectFailCause 解释连接失败：连接被拒绝、超时、串口打不开分别给出检查方向。
func connectFailCause(cfg connConfig, err error) []string {
	if cfg.mode.Serial() {
		return []string{"分析：串口打不开（" + err.Error() + "）。",
			"检查：串口是否被别的程序或另一个主窗口占用；USB 转 485 是否插好、驱动是否正常（刚插上时等几秒，串口列表会刷新）。"}
	}
	lines := []string{"分析：" + transport.DialErrText(err) + "。"}
	var dialErr *dialFailure
	if errors.As(err, &dialErr) {
		lines = append(lines, fmt.Sprintf("阶段：TCP 拨号；连接超时上限 %s，本次耗时 %s。尚未发送 Modbus 请求。", roundDur(tcpDialTimeout), roundDur(dialErr.elapsed)))
	}
	switch {
	case strings.Contains(lines[0], "拒绝"):
		lines = append(lines, "检查：IP 能到达，但这个端口没有 Modbus 服务。确认端口（默认 502）和设备的 Modbus TCP 功能已开启。")
	case strings.Contains(lines[0], "超时"):
		lines = append(lines, "检查：先 ping 设备 IP；网线、网段、网关、防火墙；设备是否上电。")
	}
	return lines
}

// logConnectFail 记一次连接失败。报文库里为它建一个会话（没有收发记录），历史报文里能看到。
func (cfg connConfig) description() string {
	desc := cfg.target
	switch {
	case cfg.mode.Serial():
		desc = fmt.Sprintf("%s %d %d%s%d", cfg.serial.Port, cfg.serial.BaudRate, cfg.serial.DataBits, cfg.serial.Parity, cfg.serial.StopBits)
	case cfg.useSim:
		desc = "内置模拟器"
	}
	return desc
}

func (ws *Workspace) logConnectFail(cfg connConfig, err error) {
	desc := cfg.description()
	e := newLogEntry(recorder.EventConnectFail, 0, fmt.Sprintf("%s %s · %s", modeName[cfg.mode], desc, errSummary(err)),
		connectFailCause(cfg, err), modbus.Packet{}, modbus.Packet{}, nil)
	e.mode = cfg.mode
	ws.log.add(e)
	if r := currentRecorder(); r != nil {
		id := cfg.recID
		if id == 0 {
			id, _ = r.StartSession(cfg.mode, desc, ws.no)
		}
		if id != 0 {
			_ = r.Log(id, e.Event)
			_ = r.EndSession(id)
		}
	}
}
