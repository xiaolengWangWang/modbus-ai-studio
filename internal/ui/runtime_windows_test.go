package ui

import (
	"strings"
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"

	"modbus-ai-studio/internal/modbus"
)

func TestWorkspaceStacksDetailsWhenNarrow(t *testing.T) {
	ws := openWS(t, test.NewTempApp(t), false)
	locked(func() {
		ws.inspect.root.Show()
		ws.win.Resize(fyne.NewSize(640, 520))
		if ws.detailsSplit.Horizontal || ws.inspect.root.Position().Y <= ws.tabs.Position().Y {
			t.Fatal("narrow workspace should stack the decoder below the traffic tabs")
		}
		ws.win.Resize(fyne.NewSize(1040, 680))
		if !ws.detailsSplit.Horizontal || ws.inspect.root.Position().X <= ws.tabs.Position().X {
			t.Fatal("wide workspace should place the decoder next to the traffic tabs")
		}
		ws.setDetailsShown(false)
		if ws.detailsSplit.Visible() {
			t.Fatal("details should remain collapsible")
		}
	})
}

func TestWindowListFindsAndSwitchesAReadingWindow(t *testing.T) {
	ws := openWS(t, test.NewTempApp(t), false)
	locked(func() {
		for i := 0; i < 13; i++ {
			def := defaultDef()
			if i == 12 {
				def.Name = "回水传感器"
			}
			ws.addWindow(def)
		}
		ws.setCurrent(ws.windows[0])
		ws.mdi.setMaxed(true)
		if len(ws.mdi.tabs.Objects) != 1 || !strings.Contains(ws.mdi.picker.Text, "13") {
			t.Fatal("many windows should use a summary and a window-list button")
		}
		test.Tap(ws.mdi.picker)
		var search *widget.Entry
		var list *widget.List
		for _, o := range pickerObjects(ws.win.Canvas().Overlays().Top()) {
			switch x := o.(type) {
			case *widget.Entry:
				search = x
			case *widget.List:
				list = x
			}
		}
		if search == nil || list == nil {
			t.Fatal("window picker is missing search or results")
		}
		search.SetText("回水传感器")
		if list.Length() != 1 {
			t.Fatalf("filtered list contains %d windows", list.Length())
		}
		list.Select(0)
		if ws.current() != ws.windows[12] || !ws.mdi.maxed || ws.win.Canvas().Overlays().Top() != nil {
			t.Fatal("selecting a window should switch while retaining maximized mode")
		}
	})
}

func TestToolWindowRemembersItsOwnSize(t *testing.T) {
	ws := openWS(t, test.NewTempApp(t), false)
	locked(func() {
		w := ws.app.NewWindow("Tool")
		w.SetContent(widget.NewLabel("Tool"))
		ws.showTool(w, "test", fyne.NewSize(700, 500), func() {})
		size := fyne.NewSize(570, 420)
		w.Resize(size)
		w.Close()
		w = ws.app.NewWindow("Tool")
		w.SetContent(widget.NewLabel("Tool"))
		ws.showTool(w, "test", fyne.NewSize(700, 500), func() {})
		if w.Canvas().Size() != size {
			t.Fatalf("reopened tool size = %v, want %v", w.Canvas().Size(), size)
		}
	})
}

func TestWindowsTrendExportName(t *testing.T) {
	at := time.Date(2026, time.December, 26, 9, 5, 3, 0, time.UTC)
	for _, tc := range []struct{ version, format, want string }{
		{"3.1.0", "csv", "trend-v3.1.0-20261226-090503.csv"},
		{"v4.2.1", "xlsx", "trend-v4.2.1-20261226-090503.xlsx"},
		{"", "json", "trend-20261226-090503.json"},
	} {
		ws := &Workspace{Version: tc.version}
		if got := ws.trendExportName(at, tc.format); got != tc.want {
			t.Errorf("trend export for %q = %q, want %q", tc.version, got, tc.want)
		}
	}
}

func TestWindowsSmartPollDiagnosticFallback(t *testing.T) {
	ws := &Workspace{}
	d := defaultDef()
	d.Start, d.Qty, d.Function = 0, 10, modbus.FuncReadHoldingRegisters
	w := &readWindow{ws: ws, def: d, smartPoll: true}
	for i, p := range []modbus.Packet{
		{Count: 10, Status: modbus.StatusException},
		{Count: 5, Status: modbus.StatusSuccess},
		{Address: 5, Count: 5, Status: modbus.StatusSuccess},
		{Address: 200, Count: 5, Status: modbus.StatusSuccess},
		{Count: 10, Status: modbus.StatusSuccess, ControlGroup: "write"},
	} {
		p.RequestID, p.Slave, p.Function, p.Dir = uint64(i+1), d.Slave, d.Function, modbus.DirRX
		ws.ring.push(p)
		if i == 0 && w.latestDiagnosticPacketID(nil) != 0 {
			t.Fatal("failed request attached to successful snapshot")
		}
	}
	if got := w.latestDiagnosticPacketID(nil); got != 3 {
		t.Fatalf("expected last successful split read 3, got %d", got)
	}
	w.lastRequestID = 2
	if got := w.latestDiagnosticPacketID(nil); got != 2 {
		t.Fatalf("cached request ID lost: %d", got)
	}
}
