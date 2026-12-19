package ui

import (
	"encoding/json"
	"strings"
	"testing"

	"fyne.io/fyne/v2/test"
	"modbus-ai-studio/internal/modbus"
)

func TestExportCenter(t *testing.T) {
	ws := openWS(t, test.NewTempApp(t), false)
	locked(func() {
		menuAction(t, ws, "导出到下游平台…")
		ws.setPoints(newPointTable([]point{{Area: modbus.AreaHoldingRegisters, Name: "温度", Type: modbus.TypeInt16, Scale: 0.1, Order: modbus.OrderAB}}))
		var name string
		var data []byte
		d := ws.exportCenter(func(n string, b []byte) { name, data = n, b })
		d.Show()
		defer d.Hide()
		top := ws.win.Canvas().Overlays().Top()
		selects := findSelects(top)
		if len(selects) != 2 {
			t.Fatalf("selectors %d", len(selects))
		}
		for _, s := range selects {
			if len(s.Options) == 2 {
				s.SetSelected("TCP")
			}
		}
		for _, s := range selects {
			if len(s.Options) != 3 {
				continue
			}
			for i, ext := range []string{".conf", ".csv", ".json"} {
				s.SetSelectedIndex(i)
				save := findButtons(top, "保存配置文件")[0]
				if save.Disabled() {
					t.Fatalf("disabled %s, target %q", ext, ws.networkTarget())
				}
				save.OnTapped()
				if !strings.HasSuffix(name, ext) || len(data) == 0 || i == 2 && !json.Valid(data) {
					t.Fatal(name, string(data))
				}
			}
		}
		if ws.session != nil {
			t.Fatal("opened connection")
		}
	})
}
func TestExportCenterEmpty(t *testing.T) {
	ws := openWS(t, test.NewTempApp(t), false)
	locked(func() {
		ws.setPoints(newPointTable(nil))
		menuAction(t, ws, "导出到下游平台…")()
		top := ws.win.Canvas().Overlays().Top()
		for _, name := range []string{"保存配置文件", "复制内容"} {
			if !findButtons(top, name)[0].Disabled() {
				t.Fatal(name)
			}
		}
	})
}

func TestExportCenterUnsupportedMode(t *testing.T) {
	ws := openWS(t, test.NewTempApp(t), false)
	locked(func() {
		ws.setPoints(newPointTable([]point{{Area: modbus.AreaHoldingRegisters, Name: "温度", Type: modbus.TypeInt16, Scale: 1, Order: modbus.OrderAB}}))
		for _, proto := range []string{protoASCII, protoASCIITCP, protoRTUTCP} {
			ws.proto.SetSelected(proto)
			d := ws.exportCenter(func(string, []byte) {})
			d.Show()
			top := ws.win.Canvas().Overlays().Top()
			save := findButtons(top, "保存配置文件")[0]
			if !save.Disabled() {
				t.Errorf("%s silently exported as TCP", proto)
			}
			for _, s := range findSelects(top) {
				if len(s.Options) == 3 {
					s.SetSelectedIndex(1)
					if save.Disabled() {
						t.Error("CSV should remain available")
					}
					s.SetSelectedIndex(2)
					if !save.Disabled() {
						t.Error("unsupported Node-RED profile enabled")
					}
				}
			}
			d.Hide()
		}
	})
}
