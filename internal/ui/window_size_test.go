package ui

import (
	"math"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"

	"modbus-ai-studio/internal/modbus"
	"modbus-ai-studio/platform"
)

func TestWorkspaceSizeMigrationAndRememberedSize(t *testing.T) {
	for _, old := range []bool{false, true} {
		a := test.NewTempApp(t)
		p := a.Preferences()
		if old {
			p.SetFloat("window.width", 1700)
			p.SetFloat("window.height", 900)
			p.SetBool("window.compactSize", true)
		}
		want := fyne.NewSize(1152, 648)
		if got := preferredWindowSize(a); got != want {
			t.Fatalf("old=%v: default/migrated size = %v, want %v", old, got, want)
		}
		p.SetFloat("window.width", 1300)
		p.SetFloat("window.height", 800)
		if got := preferredWindowSize(a); got != fyne.NewSize(1300, 800) {
			t.Fatalf("manual size was not remembered: %v", got)
		}
	}
}

func TestFitWorkspaceSizePreservesRatio(t *testing.T) {
	want := fyne.NewSize(1152, 648)
	for _, tc := range []struct {
		width, height int
		scale         float32
	}{
		{2560, 1440, 1}, {1920, 1035, 1.5}, {1000, 900, 1}, {0, 0, 0},
	} {
		got := fitWorkspaceSize(want, tc.width, tc.height, tc.scale)
		if math.Abs(float64(got.Width/got.Height-16.0/9.0)) > 0.0001 {
			t.Fatalf("%+v: ratio changed: %v", tc, got)
		}
		if tc.width > 0 && (got.Width*tc.scale > float32(tc.width-48)+0.01 || got.Height*tc.scale > float32(tc.height-72)+0.01) {
			t.Fatalf("%+v: exceeds work area: %v", tc, got)
		}
	}
}

func TestWorkspaceOpensAndResetsToModerateSize(t *testing.T) {
	ws := openWS(t, test.NewTempApp(t), false)
	locked(func() {
		minimum := ws.win.Content().MinSize()
		if minimum.Width > defaultWorkspaceSize.Width || minimum.Height > defaultWorkspaceSize.Height {
			t.Fatalf("workspace minimum %v exceeds default %v", minimum, defaultWorkspaceSize)
		}
		workW, workH := platform.WorkArea()
		want := fitWorkspaceSize(fyne.NewSize(1152, 648), workW, workH, ws.win.Canvas().Scale())
		if got := ws.win.Canvas().Size(); got != want {
			t.Fatalf("opened workspace size = %v, want %v", got, want)
		}
		customSize := fyne.NewSize(980, 560)
		ws.win.Resize(customSize)
		ws.saveWindowSize()
		if got := preferredWindowSize(ws.app); got != customSize {
			t.Fatalf("saved custom size = %v, want %v", got, customSize)
		}
		for _, item := range ws.viewMenu().Items {
			if item.Label == "恢复默认窗口大小与布局" {
				item.Action()
				if got := ws.win.Canvas().Size(); got != want {
					t.Fatalf("reset workspace size = %v, want %v", got, want)
				}
				ws.saveWindowSize()
				if got := preferredWindowSize(ws.app); got != defaultWorkspaceSize {
					t.Fatalf("saved default size = %v, want %v", got, defaultWorkspaceSize)
				}
				return
			}
		}
		t.Fatal("reset window layout action missing")
	})
}

func TestWorkspaceKeepsPacketRowsAfterNarrowing(t *testing.T) {
	ws := openWS(t, test.NewTempApp(t), false)
	locked(func() {
		ws.win.Resize(fyne.NewSize(1152, 648))
		ws.traffic.push(modbus.Packet{Dir: modbus.DirTX, Raw: []byte{1, 3}})
		ws.traffic.flush()
		small := fitWorkspaceSize(defaultWorkspaceSize, 1280, 680, 1.5)
		for _, hasReadWindow := range []bool{false, true} {
			if hasReadWindow {
				ws.win.Resize(defaultWorkspaceSize)
				ws.addWindow(defaultDef())
			}
			ws.win.Resize(small)
			if got, want := ws.traffic.list.Size().Height, ws.traffic.list.MinSize().Height; got < want {
				t.Errorf("with reading window %v: packet list is %.0f high, need %.0f for a row", hasReadWindow, got, want)
			}
		}
	})
}
