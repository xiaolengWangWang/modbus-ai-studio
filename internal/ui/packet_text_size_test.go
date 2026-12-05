package ui

import (
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/theme"
)

func TestPacketTextSizePreferenceAndIsolation(t *testing.T) {
	a := test.NewTempApp(t)
	base := theme.DefaultTheme()
	a.Settings().SetTheme(base)
	if packetTextSize(a) != 0 { t.Fatal("default must follow interface") }
	for _, v := range []int{0,10,11,12,13,14,15,16,-1,100} {
		a.Preferences().SetInt(prefPacketTextSize,v)
		want:=v
		if want<10 || want>16 { want=0 }
		if got:=packetTextSize(a);got!=want { t.Fatalf("%d: %d",v,got) }
		th:=packetTextTheme{Theme:compactTheme{base},size:want}
		size:=base.Size(theme.SizeNameText)
		if want!=0 { size=float32(want) }
		if th.Size(theme.SizeNameText)!=size || th.Size(theme.SizeNameInnerPadding)!=2 || th.Font(fyne.TextStyle{Monospace:true})!=base.Font(fyne.TextStyle{Monospace:true}) {
			t.Fatal("packet size changed other theme properties")
		}
	}
}
