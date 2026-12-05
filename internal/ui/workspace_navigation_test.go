package ui

import (
	"strings"
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
	"modbus-ai-studio/internal/modbus"
)

// Both pages are reachable without a navigation rail at wide and compact sizes.
func TestWorkspaceNavigationResponsive(t *testing.T) {
	ws := openWS(t, test.NewTempApp(t), false)
	locked(func() {
		for _, size := range []fyne.Size{fyne.NewSize(1440, 900), fyne.NewSize(960, 620)} {
			ws.win.Resize(size)
			if len(findButtons(ws.bar, "数据采集")) != 1 || len(findButtons(ws.bar, "设备控制")) != 1 {
				t.Fatal("both page switches must remain in the toolbar")
			}
			ws.controlBtn.OnTapped()
			if !ws.controlPage.root.Visible() || ws.mainSplit.Visible() || ws.pauseAllBtn.Visible() {
				t.Fatal("control page must replace the acquisition page")
			}
			ws.setReadOnly(true)
			if !ws.controlPage.write.Disabled() || !strings.Contains(ws.controlPage.safety.Text, "只读保护") {
				t.Fatal("read-only status is not reflected on the control page")
			}
			ws.acquireBtn.OnTapped()
			if ws.controlPage.root.Visible() || !ws.mainSplit.Visible() || !ws.pauseAllBtn.Visible() {
				t.Fatal("acquisition page did not restore")
			}
		}
	})
}

func TestLivePagesSeparatePacketBuffers(t *testing.T) {
	ws := openWS(t, test.NewTempApp(t), false)
	locked(func() {
		now := time.Now()
		ws.OnPacket(modbus.Packet{Time: now, Function: modbus.FuncReadHoldingRegisters, Dir: modbus.DirTX})
		ws.OnPacket(modbus.Packet{Time: now, Function: modbus.FuncReadHoldingRegisters, Dir: modbus.DirTX, ControlGroup: "g", ControlBaseline: true})
		ws.OnPacket(modbus.Packet{Time: now, Function: modbus.FuncWriteSingleRegister, Dir: modbus.DirTX, ControlGroup: "g"})
		ws.OnPacket(modbus.Packet{Time: now, Function: modbus.FuncReadHoldingRegisters, Dir: modbus.DirRX, ControlGroup: "g"})
		ws.traffic.flush()
		ws.controlBtn.OnTapped()
		p := ws.controlPage.traffic
		if len(ws.traffic.all) != 1 || len(p.all) != 3 || len(p.view) != 3 {
			t.Fatalf("incorrect separation: collection=%d control=%d", len(ws.traffic.all), len(p.all))
		}
		if got := p.text(); !strings.Contains(got, "[原值]") || !strings.Contains(got, "[控制]") || !strings.Contains(got, "[回读]") {
			t.Fatalf("missing control phases: %s", got)
		}
		p.list.Select(1)
		if !p.paused || ws.traffic.paused || ws.controlPage.inspect.packet == nil || ws.inspect.packet != nil {
			t.Fatal("control selection and pause must remain independent")
		}
		ws.clearActiveTraffic()
		if len(p.all) != 0 || len(ws.traffic.all) != 1 {
			t.Fatal("clearing control packets must not clear collection packets")
		}
		ws.acquireBtn.OnTapped()
	})
	snapshotPNG(t, ws.win, "workspace-acquisition-page.png")
	locked(func() { ws.controlBtn.OnTapped() })
	snapshotPNG(t, ws.win, "workspace-control-page.png")
}
