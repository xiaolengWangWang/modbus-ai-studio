package ui

import (
	"os"
	"os/exec"
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/theme"

	"modbus-ai-studio/platform"
)

func TestDesktopTextSizeMenuKeepsActiveSession(t *testing.T) {
	a := test.NewTempApp(t)
	platform.ConfigureApp(a)
	ws := openWS(t, a, false)
	var w *readWindow
	locked(func() {
		ws.proto.SetSelected(protoTCP)
		d := defaultDef()
		d.Start, d.Qty, d.Scan = 0, 1, 100*time.Millisecond
		w = ws.addWindow(d)
		ws.connect()
	})
	waitFor(t, 5*time.Second, "内置模拟器正常读取", func() bool { return ws.session != nil && hasData(w) })
	var owner *session
	var clientID string
	var tx int
	locked(func() {
		owner = ws.session
		clientID = owner.client.ConnectionID()
		tx = probePollTx(w)
		menu := ws.desktopTextSizeMenu()
		if menu.ChildMenu == nil || len(menu.ChildMenu.Items) != 3 || !menu.ChildMenu.Items[0].Checked {
			t.Fatal("default size menu must have three options")
		}
		menu.ChildMenu.Items[2].Action()
		if platform.DesktopTextSize(a) != 14 || a.Settings().Theme().Size(theme.SizeNameText) != 12 {
			t.Fatal("new size should only be saved for the next startup")
		}
		if ws.session != owner || owner.client.ConnectionID() != clientID {
			t.Fatal("font size selection changed the active connection")
		}
		clearOverlays(ws)
	})
	waitFor(t, 5*time.Second, "采集持续运行", func() bool {
		return ws.session == owner && owner.client.ConnectionID() == clientID && probePollTx(w) > tx && hasData(w)
	})
}

func TestDesktopComfortTextSizeConnectionBar(t *testing.T) {
	// Desktop text size is applied at startup. Use a fresh Fyne process so
	// earlier windows and renderer caches cannot affect the captured pixels.
	const child = "MODBUS_TEST_COMFORT_STARTUP"
	if os.Getenv(child) != "1" {
		exe, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(exe, "-test.run=^TestDesktopComfortTextSizeConnectionBar$", "-test.timeout=2m")
		cmd.Env = append(os.Environ(), child+"=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("comfort startup: %v\n%s", err, out)
		}
		return
	}
	a := test.NewTempApp(t)
	platform.SaveDesktopTextSize(a, 14)
	platform.ConfigureApp(a)
	ws := openWS(t, a, false)
	locked(func() {
		ws.useSim.SetChecked(false)
		ws.proto.SetSelected(protoTCP)
		ws.setNetworkTarget("192.168.1.100:502")
		ws.timeoutE.SetText("1000")
		ws.win.Resize(fyne.NewSize(1152, 648))
		ws.setInputsEnabled(false)
		if !ws.targetIP.Disabled() || !ws.targetPort.Disabled() || ws.timeoutE.Disabled() {
			t.Fatal("font size must not change connection locking")
		}
		if a.Settings().Theme().Size(theme.SizeNameText) != 14 {
			t.Fatal("saved comfort size was not applied")
		}
		img := captureConnectionBar(t, ws, "desktop-comfort-text-size")
		assertReadableConnectionText(t, img, ws.targetIP, "comfort IP")
		assertReadableConnectionText(t, img, ws.targetPort, "comfort Port")
		assertReadableConnectionText(t, img, ws.timeoutE, "comfort timeout")
	})
}
