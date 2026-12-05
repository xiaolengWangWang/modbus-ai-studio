//go:build windows

package ui

import (
	"testing"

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
