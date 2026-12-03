package ui

import (
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"

	"modbus-ai-studio/internal/modbus"
)

func TestMainInspectorCollapsesUntilSelection(t *testing.T) {
	ws := openWS(t, test.NewTempApp(t), false)
	locked(func() {
		ws.inspect.collapseIfEmpty()
		ws.detailsSplit.Resize(fyne.NewSize(900, 300))
		ws.detailsSplit.Refresh()
		if ws.inspect.root.Visible() {
			t.Fatal("empty main inspector should be hidden")
		}
		if ws.tabs.Size().Width != ws.detailsSplit.Size().Width {
			t.Fatalf("tabs should use full width: %v vs %v", ws.tabs.Size(), ws.detailsSplit.Size())
		}
		ws.inspect.showPacket(modbus.Packet{Status: modbus.StatusTimeout})
		if !ws.inspect.root.Visible() {
			t.Fatal("packet selection should show inspector")
		}
		ws.inspect.clear()
		ws.inspect.showLog(logEntry{})
		if !ws.inspect.root.Visible() {
			t.Fatal("log selection should show inspector")
		}
		ws.inspect.clear()
		w := ws.addWindow(defaultDef())
		w.sel = 0
		ws.inspect.showRegister(w)
		if !ws.inspect.root.Visible() {
			t.Fatal("register selection should show inspector")
		}
		ws.detailsSplit.Hide()
		ws.inspect.clear()
		ws.inspect.showPacket(modbus.Packet{})
		if ws.detailsSplit.Visible() {
			t.Fatal("selection must not override hidden bottom preference")
		}
		standalone := newInspector(ws)
		standalone.clear()
		if !standalone.root.Visible() {
			t.Fatal("independent inspector should remain visible")
		}
	})
}
