package ui

import (
	"bytes"
	"errors"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"

	"modbus-ai-studio/internal/modbus"
	"modbus-ai-studio/internal/recorder"
	"modbus-ai-studio/internal/simulator"
)

// 数据库文件选择和文件操作必须指向同一个文件。
func TestHistorySelectsArchivedDatabaseAndCopiesItsPath(t *testing.T) {
	oldOpen, oldFolder := openFileFn, showInFolderFn
	var opened, shown string
	openFileFn = func(path string) error { opened = path; return nil }
	showInFolderFn = func(path string) error { shown = path; return nil }
	t.Cleanup(func() { openFileFn, showInFolderFn = oldOpen, oldFolder })
	path := filepath.Join(t.TempDir(), "packets.db")
	r, err := recorder.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	SetRecorder(r, path, nil)
	t.Cleanup(func() { SetRecorder(nil, "", nil); r.Close() })
	archive := filepath.Join(filepath.Dir(path), "packets-000001.db")
	a, err := recorder.Open(archive)
	if err != nil {
		t.Fatal(err)
	}
	id, err := a.StartSession(modbus.ModeTCP, "archive:502", 2)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Log(id, recorder.Event{Kind: recorder.EventReadFail, Detail: "归档日志"}); err != nil {
		t.Fatal(err)
	}
	a.Close()
	ws := openWS(t, test.NewTempApp(t), false)
	locked(ws.openHistory)
	var files *widget.Select
	locked(func() {
		for _, sel := range findSelects(ws.historyWin.Content()) {
			if slices.Contains(sel.Options, "packets-000001.db") {
				files = sel
			}
		}
	})
	if files == nil {
		t.Fatal("历史窗口应能选择旧数据库文件")
	}
	locked(func() { files.SetSelected("packets-000001.db") })
	waitFor(t, 3*time.Second, "显示旧文件中的会话", func() bool {
		for _, sel := range findSelects(ws.historyWin.Content()) {
			if strings.Contains(sel.Selected, "archive:502") {
				return true
			}
		}
		return false
	})
	locked(func() {
		findButtons(ws.historyWin.Content(), "复制路径")[0].OnTapped()
		if got := ws.app.Clipboard().Content(); got != archive {
			t.Errorf("应复制所选文件路径：%s", got)
		}
		findButtons(ws.historyWin.Content(), "所在文件夹")[0].OnTapped()
		if opened != "" || shown != archive {
			t.Errorf("应只打开所选文件夹：外部程序 %s，文件夹 %s", opened, shown)
		}
	})
	snapshotPNG(t, ws.historyWin, "history-rotation.png")
}

// “打开文件…”能查看数据目录以外的数据库，例如 Web 版下载的按天记录（文件名不是本机的编号格式，列表里没有）。
func TestHistoryOpensOtherDatabaseFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "packets.db")
	r, err := recorder.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	SetRecorder(r, path, nil)
	t.Cleanup(func() { SetRecorder(nil, "", nil); r.Close() })

	web, err := recorder.OpenDaily(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id, err := web.StartSession(modbus.ModeTCP, "web:502", 0)
	if err != nil {
		t.Fatal(err)
	}
	web.Record(id, modbus.Packet{Time: time.Now(), Mode: modbus.ModeTCP, Dir: modbus.DirTX, Slave: 1, Function: 3, Raw: []byte{0, 1, 0, 0, 0, 6, 1, 3, 0, 0, 0, 2}, Status: modbus.StatusSent})
	if err := web.Log(id, recorder.Event{Kind: recorder.EventReadFail, Detail: "Web 版日志"}); err != nil {
		t.Fatal(err)
	}
	webFile := web.Path()
	if err := web.Close(); err != nil {
		t.Fatal(err)
	}

	old := pickDatabaseFn
	pickDatabaseFn = func(_ fyne.Window, done func(string)) { done(webFile) }
	t.Cleanup(func() { pickDatabaseFn = old })
	ws := openWS(t, test.NewTempApp(t), false)
	locked(ws.openHistory)
	locked(func() { findButtons(ws.historyWin.Content(), "打开文件…")[0].OnTapped() })
	var label string
	waitFor(t, 3*time.Second, "显示其他文件中的会话", func() bool { // waitFor 已在界面锁内调用
		for _, sel := range findSelects(ws.historyWin.Content()) {
			if strings.Contains(sel.Selected, "web:502") {
				label = sel.Selected
			}
		}
		return label != ""
	})
	if !strings.Contains(label, "文件内的连接分段") {
		t.Errorf("其他文件里没结束的连接应标为文件内的连接分段：%s", label)
	}
	locked(func() {
		named := false
		for _, sel := range findSelects(ws.historyWin.Content()) {
			named = named || sel.Selected == filepath.Base(webFile)+"（其他文件）"
		}
		if !named {
			t.Error("数据库文件下拉框应选中并标注打开的其他文件")
		}
		findButtons(ws.historyWin.Content(), "复制路径")[0].OnTapped()
		if got := ws.app.Clipboard().Content(); got != webFile {
			t.Errorf("复制路径应是打开的文件：%s", got)
		}
	})
	waitFor(t, 3*time.Second, "读出其他文件的日志", func() bool {
		for _, l := range findLabels(ws.historyWin.Content()) {
			if strings.Contains(l.Text, "日志 1 条") {
				return true
			}
		}
		return false
	})
}

// findLabels 找出界面里全部文字标签。
func findLabels(o fyne.CanvasObject) []*widget.Label {
	switch x := o.(type) {
	case *widget.Label:
		return []*widget.Label{x}
	case *fyne.Container:
		var out []*widget.Label
		for _, c := range x.Objects {
			out = append(out, findLabels(c)...)
		}
		return out
	case fyne.Widget:
		var out []*widget.Label
		for _, c := range test.WidgetRenderer(x).Objects() {
			out = append(out, findLabels(c)...)
		}
		return out
	}
	return nil
}

// 刷新应重读当前会话；会话的计数和结束时间变化后，仍按 ID 保留选择。
func TestHistoryRefreshKeepsSessionAndReloadsLogs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "packets.db")
	r, err := recorder.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	SetRecorder(r, path, nil)
	t.Cleanup(func() { SetRecorder(nil, "", nil); r.Close() })
	id, err := r.StartSession(modbus.ModeTCP, "192.168.1.10:502", 1)
	if err != nil {
		t.Fatal(err)
	}
	ws := openWS(t, test.NewTempApp(t), false)
	locked(ws.openHistory)
	var sel *widget.Select
	var info *widget.Label
	var refresh *widget.Button
	// 连接列表在后台读取
	waitFor(t, 3*time.Second, "列出连接", func() bool {
		for _, s := range findSelects(ws.historyWin.Content()) {
			if strings.Contains(s.Selected, "192.168.1.10:502") {
				sel = s
			}
		}
		return sel != nil
	})
	locked(func() {
		refresh = findButtons(ws.historyWin.Content(), "刷新")[0]
		var walk func(fyne.CanvasObject)
		walk = func(o fyne.CanvasObject) {
			switch x := o.(type) {
			case *widget.Label:
				if strings.HasPrefix(x.Text, "报文共 ") || strings.HasPrefix(x.Text, "正在读取") || x.Text == "" {
					info = x
				}
			case *fyne.Container:
				for _, c := range x.Objects {
					walk(c)
				}
			case *container.Scroll:
				walk(x.Content)
			}
		}
		walk(ws.historyWin.Content())
	})
	if sel == nil || info == nil {
		t.Fatal("历史窗口应显示会话和记录摘要")
	}
	waitFor(t, 3*time.Second, "初次加载", func() bool { return strings.Contains(info.Text, "日志 0 条") })
	if err := r.Log(id, recorder.Event{Kind: recorder.EventReadFail, Detail: "测试超时"}); err != nil {
		t.Fatal(err)
	}
	r.EndSession(id)
	if _, err := r.StartSession(modbus.ModeTCP, "192.168.1.20:502", 1); err != nil {
		t.Fatal(err)
	}
	tap(refresh)
	waitFor(t, 3*time.Second, "刷新当前会话的日志", func() bool { return strings.Contains(info.Text, "日志 1 条") })
	locked(func() {
		if !strings.Contains(sel.Selected, "192.168.1.10:502") || strings.Contains(sel.Selected, "进行中") {
			t.Errorf("刷新应保留原会话，并更新结束状态：%s", sel.Selected)
		}
	})
	snapshotPNG(t, ws.historyWin, "modbus-ai-history.png")
}

// 连接期间的全部收发存进 SQLite，每次连接一个会话；历史报文窗口能选会话并载入记录。
func TestRecordingAndHistory(t *testing.T) {
	r, err := recorder.Open(filepath.Join(t.TempDir(), "packets.db"))
	if err != nil {
		t.Fatal(err)
	}
	SetRecorder(r, "packets.db", nil)
	t.Cleanup(func() {
		SetRecorder(nil, "", nil)
		r.Close()
	})
	a := test.NewTempApp(t)
	ws := openWS(t, a, false)
	locked(func() { ws.addWindow(defaultDef()) })
	tap(ws.connBtn)
	waitFor(t, 5*time.Second, "收到数据", func() bool { return hasData(ws.windows[0]) })
	locked(func() { ws.disconnect() })
	var ss []recorder.Session
	waitFor(t, 3*time.Second, "记录写入数据库", func() bool {
		ss, _ = r.Sessions(10)
		return len(ss) == 1 && ss[0].Packets >= 2 && !ss[0].End.IsZero()
	})
	if ss[0].Mode != modbus.ModeRTUOverTCP || !strings.Contains(ss[0].Target, "内置模拟器") || ss[0].Window != ws.no {
		t.Errorf("会话 %+v", ss[0])
	}
	ps, err := r.Packets(ss[0].ID, 10)
	if err != nil || ps[0].Dir != modbus.DirTX || ps[0].Status != modbus.StatusSent || len(ps[0].Raw) != 8 {
		t.Errorf("第一条应是请求：%+v %v", ps, err)
	}

	locked(func() { ws.openHistory() })
	hw := ws.tools[len(ws.tools)-1]
	var sel *widget.Select
	var labels []*widget.Label
	var walk func(o fyne.CanvasObject)
	walk = func(o fyne.CanvasObject) {
		switch x := o.(type) {
		case *widget.Select:
			sel = x
		case *widget.Label:
			labels = append(labels, x)
		case *fyne.Container:
			for _, c := range x.Objects {
				walk(c)
			}
		}
	}
	walk(hw.Content())
	// 连接列表在后台读取
	waitFor(t, 3*time.Second, "历史报文列出这次连接", func() bool {
		return sel != nil && len(sel.Options) == 1 && strings.Contains(sel.Options[0], "内置模拟器")
	})
	locked(func() { sel.SetSelected(sel.Options[0]) })
	waitFor(t, 3*time.Second, "载入记录", func() bool {
		for _, l := range labels {
			if strings.HasPrefix(l.Text, "报文共 ") {
				return true
			}
		}
		return false
	})
}

func TestSessionLabelsDistinguishRepeatedConnectionFailures(t *testing.T) {
	start := time.Date(2026, 10, 5, 17, 0, 0, 0, time.Local)
	first := recorder.Session{ID: 41, Start: start, Mode: modbus.ModeTCP, Target: "127.0.0.1:502", Window: 1, Faults: 1}
	second := first
	second.ID = 42
	if sessionLabel(first, false) == sessionLabel(second, false) {
		t.Fatal("同一秒内重复连接失败的两个会话，在历史列表中必须能分别选择")
	}
}

func TestFaultLogIsStoredBeforeAddReturns(t *testing.T) {
	r, err := recorder.Open(filepath.Join(t.TempDir(), "packets.db"))
	if err != nil {
		t.Fatal(err)
	}
	SetRecorder(r, "packets.db", nil)
	t.Cleanup(func() { SetRecorder(nil, "", nil); r.Close() })
	id, err := r.StartSession(modbus.ModeTCP, "127.0.0.1:502", 1)
	if err != nil {
		t.Fatal(err)
	}
	ws := &Workspace{log: newFaultLog(test.NewTempApp(t))}
	ws.addLog(logEntry{Event: recorder.Event{Kind: recorder.EventReadFail, Detail: "超时"}}, id)
	events, err := r.Events(id)
	if err != nil || len(events) != 1 || events[0].Detail != "超时" {
		t.Fatalf("日志返回后数据库应已保存记录：%+v %v", events, err)
	}
	ws.no = 1
	ws.logConnectFail(connConfig{mode: modbus.ModeTCP, target: "127.0.0.1:502"}, errors.New("connection refused"))
	sessions, err := r.Sessions(10)
	if err != nil || len(sessions) != 2 {
		t.Fatalf("连接失败返回后应已创建历史会话：%+v %v", sessions, err)
	}
	events, err = r.Events(sessions[0].ID)
	if err != nil || len(events) != 1 || events[0].Kind != recorder.EventConnectFail {
		t.Fatalf("连接失败返回后应已保存日志：%+v %v", events, err)
	}
}

// 读取失败和连接失败记进日志：同一种错误连续出现只记一条，带原因分析和抓到的原始报文，恢复时再记一条；
// 都存进报文库。
func TestFaultLog(t *testing.T) {
	r, err := recorder.Open(filepath.Join(t.TempDir(), "packets.db"))
	if err != nil {
		t.Fatal(err)
	}
	SetRecorder(r, "packets.db", nil)
	t.Cleanup(func() {
		SetRecorder(nil, "", nil)
		r.Close()
	})
	a := test.NewTempApp(t)
	ws := openWS(t, a, false)
	var w *readWindow
	locked(func() {
		d := defaultDef()
		d.Start, d.Qty, d.Scan = 346, 4, 100*time.Millisecond
		w = ws.addWindow(d)
	})
	tap(ws.connBtn)
	waitFor(t, 5*time.Second, "收到数据", func() bool { return hasData(w) })
	exc := simulator.Faults{Exceptions: []simulator.ExceptionRange{{AddrRange: simulator.AddrRange{Start: 346, Count: 4}, Code: modbus.ExceptionIllegalDataAddress}}}
	locked(func() { ws.session.sim.SetFaults(exc) })
	waitFor(t, 5*time.Second, "出错 5 次以上", func() bool {
		w.mu.Lock()
		defer w.mu.Unlock()
		return w.faultN >= 5
	})
	locked(func() { ws.session.sim.SetFaults(simulator.Faults{}) })
	waitFor(t, 5*time.Second, "恢复正常的日志", func() bool {
		n := len(ws.log.entries)
		return n > 0 && ws.log.entries[n-1].Kind == recorder.EventReadOK
	})
	var es []logEntry
	locked(func() { es = slices.Clone(ws.log.entries) })
	if len(es) != 3 || es[0].Kind != recorder.EventConnect || es[1].Kind != recorder.EventReadFail {
		t.Fatalf("应只有连接建立、一条读取失败和一条恢复：%+v", es)
	}
	if !strings.Contains(es[0].Detail, "本机 127.0.0.1:") {
		t.Errorf("连接建立应记下两端地址：%q", es[0].Detail)
	}
	fail := es[1]
	for _, s := range []string{"窗口 1 · Slave 1 · 03 · 40347–40350 · 异常 02"} {
		if !strings.Contains(fail.Detail, s) {
			t.Errorf("结论 %q 缺少 %q", fail.Detail, s)
		}
	}
	// 附带出错前这条连接上最近的收发，像抓包一样看得到前后经过
	for _, s := range []string{"分析：异常 02", "逐个探测可读地址", "发送的请求：", "收到的响应：", "异常码", "出错前这条连接上最近"} {
		if !strings.Contains(fail.Analysis, s) {
			t.Errorf("分析缺少 %q：\n%s", s, fail.Analysis)
		}
	}
	if len(fail.TX) != 8 || len(fail.RX) != 5 || fail.RX[1] != 0x83 {
		t.Errorf("抓到的报文 TX % X RX % X", fail.TX, fail.RX)
	}
	if !strings.Contains(es[2].Detail, "恢复正常，出错") {
		t.Errorf("恢复 %q", es[2].Detail)
	}
	locked(func() {
		ws.tabs.Select(ws.logTab)
		ws.log.list.Select(1)
	})
	snapshotPNG(t, ws.win, "modbus-ai-log.png")
	locked(func() { ws.disconnect() })

	// 连接失败：端口上没有服务
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := ln.Addr().String()
	ln.Close()
	locked(func() {
		ws.useSim.SetChecked(false)
		ws.proto.SetSelected(protoTCP)
		ws.setNetworkTarget(addr)
	})
	tap(ws.connBtn)
	waitFor(t, 5*time.Second, "连接失败的日志", func() bool {
		n := len(ws.log.entries)
		return n > 0 && ws.log.entries[n-1].Kind == recorder.EventConnectFail
	})
	locked(func() {
		e := ws.log.entries[len(ws.log.entries)-1]
		if !strings.Contains(e.Detail, addr) || !strings.Contains(e.Analysis, "连接被拒绝") {
			t.Errorf("连接失败 %+v", e)
		}
	})

	var ss []recorder.Session
	waitFor(t, 3*time.Second, "日志写进报文库", func() bool {
		ss, _ = r.Sessions(10)
		return len(ss) == 2 && ss[0].Faults == 1 && ss[1].Faults == 1
	})
	if !strings.Contains(sessionLabel(ss[0], false), "连接失败") {
		t.Errorf("连接失败的会话 %q", sessionLabel(ss[0], false))
	}
	ev, err := r.Events(ss[1].ID)
	ev = slices.DeleteFunc(ev, func(e recorder.Event) bool { return e.Kind == "CAPTURE" })
	if err != nil || len(ev) != 3 || ev[0].Kind != recorder.EventConnect || ev[1].Kind != recorder.EventReadFail ||
		!bytes.Equal(ev[1].RX, fail.RX) || ev[1].Analysis != fail.Analysis {
		t.Fatalf("报文库里的日志 %+v %v", ev, err)
	}
}

// 会话标签：进行中的连接写“进行中”，没有结束时间又不在进行的是程序异常退出留下的。
func TestSessionLabelRunning(t *testing.T) {
	s := recorder.Session{ID: 3, Start: time.Date(2026, 10, 6, 9, 0, 0, 0, time.Local), Mode: modbus.ModeTCP, Target: "10.0.0.1:502", Window: 1}
	if l := sessionLabel(s, true); !strings.Contains(l, "进行中") {
		t.Errorf("进行中的会话：%s", l)
	}
	if l := sessionLabel(s, false); !strings.Contains(l, "未正常断开") {
		t.Errorf("异常退出留下的会话：%s", l)
	}
	s.End = s.Start.Add(time.Minute)
	if l := sessionLabel(s, false); !strings.Contains(l, "09:01:00") {
		t.Errorf("已结束的会话应写结束时间：%s", l)
	}
}
