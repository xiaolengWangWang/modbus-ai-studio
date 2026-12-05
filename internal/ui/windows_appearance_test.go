//go:build windows

package ui

import (
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/theme"

	"modbus-ai-studio/platform"
)

func TestWindowsAppearanceConnectionScreenshots(t *testing.T) {
	for _, option := range platform.WindowsAppearanceOptions() {
		t.Run(option.ID, func(t *testing.T) {
			a := test.NewTempApp(t)
			platform.SaveWindowsAppearance(a, option.ID)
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
					t.Fatal("theme changed connection lock semantics")
				}
				th := ws.app.Settings().Theme()
				v := ws.app.Settings().ThemeVariant()
				input := connectionParameterTheme{th}
				for _, name := range []fyne.ThemeColorName{theme.ColorNameForeground, theme.ColorNameDisabled} {
					if input.Color(name, v) != th.Color(theme.ColorNameForeground, v) {
						t.Fatalf("%s input text no longer matches the low-glare palette", option.ID)
					}
				}
				img := captureConnectionBar(t, ws, "windows-appearance-"+option.ID)
				assertReadableConnectionText(t, img, ws.targetIP, option.ID+" IP")
				assertReadableConnectionText(t, img, ws.targetPort, option.ID+" Port")
				assertReadableConnectionText(t, img, ws.timeoutE, option.ID+" timeout")
			})
		})
	}
}

func TestWindowsLiveAppearanceKeepsConnection(t *testing.T) {
	a:=test.NewTempApp(t)
	platform.SaveWindowsAppearance(a,"sand")
	platform.ConfigureApp(a)
	ws:=openWS(t,a,false)
	var w *readWindow
	locked(func(){
		ws.proto.SetSelected(protoTCP)
		d:=defaultDef()
		d.Start,d.Qty,d.Scan=0,1,100*time.Millisecond
		w=ws.addWindow(d)
		ws.connect()
	})
	waitFor(t,5*time.Second,"模拟器采集正常",func()bool{return ws.session!=nil && hasData(w)})
	var owner *session
	var id string
	var before int
	locked(func(){
		owner=ws.session
		id=owner.client.ConnectionID()
		before=probePollTx(w)
		ws.win.Resize(fyne.NewSize(1152,648))
		original:=a.Settings().Theme().Color(theme.ColorNameBackground,a.Settings().ThemeVariant())
		if !platform.ChangeWindowsAppearance(a,"industrial-blue"){t.Fatal("live palette failed")}
		ws.refreshAppearance()
		if a.Settings().Theme().Color(theme.ColorNameBackground,a.Settings().ThemeVariant())==original ||
			ws.session!=owner || owner.client.ConnectionID()!=id || !ws.targetIP.Disabled() || ws.timeoutE.Disabled(){
			t.Fatal("palette switch changed connection or failed to change colors")
		}
		img:=captureConnectionBar(t,ws,"windows-live-appearance-industrial-blue")
		assertReadableConnectionText(t,img,ws.targetIP,"live IP")
		assertReadableConnectionText(t,img,ws.targetPort,"live Port")
		assertReadableConnectionText(t,img,ws.timeoutE,"live timeout")
	})
	waitFor(t,5*time.Second,"主题切换后采集继续",func()bool{return ws.session==owner && owner.client.ConnectionID()==id && probePollTx(w)>before && hasData(w)})
}
