package ui

import (
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
	"modbus-ai-studio/internal/modbus"
)

func TestIndependentLiveTrafficTabs(t *testing.T) {
	ws := openWS(t, test.NewTempApp(t), false)
	locked(func() {
		if len(ws.tabs.Items) != 5 || ws.tabs.Items[0].Text != "采集报文" ||
			ws.tabs.Items[1] != ws.controlTab || ws.tabs.Items[2] != ws.logTab ||
			ws.tabs.Items[3] != ws.probeTab || ws.tabs.Items[4] != ws.diagTab {
			t.Fatal("expected acquisition, control, log, probe and diagnostic workbench tabs")
		}
		// Control-related reads must follow the write, not the polling stream.
		frames := []modbus.Packet{
			{Function: modbus.FuncReadHoldingRegisters, Dir: modbus.DirTX},
			{Function: modbus.FuncReadHoldingRegisters, Dir: modbus.DirTX, ControlGroup: "a", ControlBaseline: true},
			{Function: modbus.FuncWriteSingleRegister, Dir: modbus.DirTX, ControlGroup: "a"},
			{Function: modbus.FuncReadHoldingRegisters, Dir: modbus.DirRX, ControlGroup: "a"},
		}
		for _, p := range frames {
			ws.OnPacket(p)
		}
		ws.traffic.flush()
		ws.tabs.Select(ws.controlTab)
		c := ws.controlTraffic
		c.flush()
		if len(ws.traffic.all) != 1 || len(c.all) != 3 || len(c.view) != 3 {
			t.Fatalf("mixed streams: acquisition=%d control=%d", len(ws.traffic.all), len(c.all))
		}
		c.setPaused(true)
		if ws.traffic.paused {
			t.Fatal("control display pause must not pause acquisition display")
		}
		c.filter.SetSelected(filterTX)
		if len(c.view) != 2 || len(ws.traffic.view) != 1 {
			t.Fatal("control filters must not affect acquisition")
		}
		c.clear()
		if len(c.all) != 0 || len(ws.traffic.all) != 1 {
			t.Fatal("control clear must not clear acquisition")
		}
		ws.tabs.SelectIndex(0)
		if ws.activeTraffic() != ws.traffic {
			t.Fatal("acquisition tab did not restore")
		}
	})
}

func TestPacketPanelCollapseToggle(t *testing.T) {
	a := test.NewTempApp(t)
	ws := openWS(t, a, false)
	locked(func() {
		ws.win.Resize(fyne.NewSize(1040, 680))
		ws.setDetailsShown(true)
		ws.tabs.Select(ws.controlTab)
		before := ws.tiles.Size().Height
		ws.detailsToggle.OnTapped()
		if ws.detailsSplit.Visible() || ws.detailsItem.Checked || ws.detailsToggle.Text != "展开报文" {
			t.Fatal("collapse control and View menu must agree")
		}
		if ws.tiles.Size().Height <= before {
			t.Fatal("collapsed packet panel must return its space to registers")
		}
		ws.OnPacket(modbus.Packet{Function: modbus.FuncReadHoldingRegisters, Dir: modbus.DirTX})
		ws.OnPacket(modbus.Packet{Function: modbus.FuncWriteSingleRegister, Dir: modbus.DirTX})
		ws.detailsToggle.OnTapped()
		if !ws.detailsSplit.Visible() || !ws.detailsItem.Checked || ws.detailsToggle.Text != "收起报文" {
			t.Fatal("expand control and View menu must agree")
		}
		if ws.tabs.Selected() != ws.controlTab || len(ws.controlTraffic.all) != 1 {
			t.Fatal("control packets or selected tab lost while collapsed")
		}
		ws.tabs.SelectIndex(0)
		ws.traffic.flush()
		if len(ws.traffic.all) != 1 {
			t.Fatal("acquisition packets lost while collapsed")
		}
		ws.detailsItem.Action()
		if ws.detailsToggle.Text != "展开报文" {
			t.Fatal("menu change must update footer command")
		}
	})
	snapshotPNG(t, ws.win, "workspace-packets-collapsed.png")
	locked(func() { ws.detailsToggle.OnTapped() })
	snapshotPNG(t, ws.win, "workspace-packets-expanded.png")
}
