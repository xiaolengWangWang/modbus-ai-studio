package ui

import (
	"bytes"
	"context"
	"encoding/csv"
	"strings"
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
	"modbus-ai-studio/internal/modbus"
	"modbus-ai-studio/internal/points"
	"modbus-ai-studio/internal/recorder"
)

func TestDraftVerificationScope(t *testing.T) {
	d := defaultDef()
	d.Function = modbus.FuncReadHoldingRegisters
	d.Start, d.Qty, d.Slave = 100, 8, 7
	states := []int8{1, 2, 1, -1, -2, -3, -4, 0}
	o := draftOptions{first: 101, last: 107, prefix: "温度"}
	for _, batch := range []bool{false, true} {
		o.batch = batch
		data, err := o.csv(d, states)
		if err != nil {
			t.Fatal(err)
		}
		imp, _, err := points.ParseCSVPreview(context.Background(), data, points.CSVDecodeOptions{}, nil)
		if err != nil {
			t.Fatal(err)
		}
		n := 1
		if batch {
			n++
		}
		if len(imp.Points) != n || imp.Points[n-1].Name != "温度_0102" || imp.Points[n-1].Offset != 102 {
			t.Fatalf("bad rows: %s", data)
		}
		if strings.Contains(string(data), "未逐点验证") != batch {
			t.Fatalf("batch label: %s", data)
		}
		for _, p := range imp.Points {
			if p.RW || p.Offset < 101 || p.Offset > 102 {
				t.Fatalf("wrong point %+v", p)
			}
		}
	}
	for _, bad := range []draftOptions{{99, 100, "", false}, {101, 101, "", false}, {102, 101, "", true}, {100, 107, "=cmd", false}, {103, 107, "", true}} {
		if _, err := bad.csv(d, states); err == nil {
			t.Fatalf("invalid scope accepted: %+v", bad)
		}
	}
}

func TestDraftBatchOnlyPreview(t *testing.T) {
	ws := openWS(t, test.NewTempApp(t), false)
	locked(func() {
		d := defaultDef()
		d.Qty = 2
		ws.exportProbeDraft(d, []int8{2, 2})
		top := ws.win.Canvas().Overlays().Top()
		b := findButtons(top, "导出只读 CSV")
		if len(b) != 1 || !b[0].Disabled() {
			t.Fatal("batch export enabled without opt in")
		}
		findButtons(top, "取消")[0].OnTapped()
	})
}

func TestFaultLogFilterCopyAndExport(t *testing.T) {
	ws := openWS(t, test.NewTempApp(t), false)
	locked(func() {
		l := ws.log
		l.follow.SetChecked(false)
		l.set([]logEntry{
			{Event: recorder.Event{Kind: recorder.EventReadFail, Window: 1, Detail: "窗口 1 · Slave 20 · 03 · 40001", Analysis: "超时"}},
			{Event: recorder.Event{Kind: recorder.EventReadFail, Window: 2, Detail: "窗口 2 · Slave 2 · 03 · 40001", Analysis: "超时\nCRC, mismatch", TX: []byte{1, 3}, RX: []byte{0xab}}},
			{Event: recorder.Event{Kind: recorder.EventReadOK, Window: 2, Detail: "窗口 2 · Slave 2 · 03 · 40001"}},
		})
		l.level.SetSelected("ERROR")
		l.query.SetText("站号:2 FC03 超时")
		if len(l.visible) != 1 || l.visible[0] != 1 {
			t.Fatalf("bad indices %v", l.visible)
		}
		l.list.Select(0)
		if ws.inspect.event == nil || ws.inspect.event.Window != 2 {
			t.Fatal("incorrect selected evidence")
		}
		l.copyBtn.OnTapped()
		if got := ws.app.Clipboard().Content(); !strings.Contains(got, "CRC") || strings.Contains(got, "Slave 20") {
			t.Fatalf("clipboard %s", got)
		}
		var exported []logEntry
		l.onExport = func(es []logEntry) { exported = es }
		l.exportBtn.OnTapped()
		l.query.SetText("missing")
		if ws.inspect.event != nil || !l.copyBtn.Disabled() || !l.exportBtn.Disabled() {
			t.Fatal("stale selection")
		}
		if len(exported) != 1 {
			t.Fatal("unexpected export scope")
		}
		data, err := faultLogCSV(context.Background(), exported)
		if err != nil {
			t.Fatal(err)
		}
		rows, err := csv.NewReader(bytes.NewReader(data)).ReadAll()
		if err != nil || len(rows) != 2 || rows[1][5] != "超时\nCRC, mismatch" || rows[1][6] != "01 03" || rows[1][7] != "AB" {
			t.Fatalf("CSV: %q %v", data, err)
		}
		l.query.SetText("窗口:2 crc")
		if len(l.visible) != 1 {
			t.Fatal("case insensitive search failed")
		}
		l.set(nil)
		if len(l.visible) != 0 || len(l.entries) != 0 {
			t.Fatal("clear failed")
		}
	})
}

func TestFaultLogFilteredEviction(t *testing.T) {
	a := test.NewTempApp(t)
	locked(func() {
		l := newFaultLog(a)
		l.query.SetText("match")
		es := make([]logEntry, maxLog)
		es[0].Detail = "match old"
		es[maxLog-1].Detail = "match keep"
		l.set(es)
		l.add(logEntry{Event: recorder.Event{Detail: "ignore"}})
		l.add(logEntry{Event: recorder.Event{Detail: "match new"}})
		l.copyBtn.OnTapped()
		got := a.Clipboard().Content()
		if len(l.visible) != 2 || strings.Contains(got, "old") || !strings.Contains(got, "keep") || !strings.Contains(got, "new") {
			t.Fatal(got)
		}
	})
}

func TestDraftToImportNeedsConfirmation(t *testing.T) {
	ws := openWS(t, test.NewTempApp(t), false)
	locked(func() {
		d := defaultDef()
		d.Start, d.Qty, d.Function = 0, 3, modbus.FuncReadHoldingRegisters
		ws.exportProbeDraft(d, []int8{1, 2, -1})
		top := ws.win.Canvas().Overlays().Top()
		buttons := findButtons(top, "转到导入预览")
		if len(buttons) != 1 || buttons[0].Disabled() {
			t.Fatal("missing preview")
		}
		buttons[0].OnTapped()
	})
	waitFor(t, 5*time.Second, "草稿导入预览", func() bool { return ws.importPreview })
	locked(func() {
		if len(ws.windows) != 0 || len(ws.points) != 0 {
			t.Fatal("preview applied automatically")
		}
		top := ws.win.Canvas().Overlays().Top()
		findButtons(top, "应用点表")[0].OnTapped()
		p, ok := ws.points.Get(modbus.AreaHoldingRegisters, 0)
		if !ok || p.RW || p.Name != "HR_0000" || len(ws.points) != 1 {
			t.Fatalf("unexpected draft %+v", ws.points)
		}
		clearOverlays(ws)
	})
}

func TestLogFilterLayout(t *testing.T) {
	ws := openWS(t, test.NewTempApp(t), false)
	locked(func() {
		ws.tabs.Select(ws.logTab)
		for _, size := range []fyne.Size{fyne.NewSize(1040, 680), fyne.NewSize(960, 620)} {
			ws.win.Resize(size)
			head := ws.log.root.(*fyne.Container).Objects[0]
			at := fyne.CurrentApp().Driver().AbsolutePositionForObject
			if ws.log.list.Size().Height < 24 || at(ws.log.list).Y < at(head).Y+head.Size().Height {
				t.Errorf("window %v log list %v, toolbar %v", size, ws.log.list.Size(), head.Size())
			}
		}
	})
}
