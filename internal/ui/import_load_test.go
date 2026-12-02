package ui

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/storage"
	"fyne.io/fyne/v2/test"

	"modbus-ai-studio/internal/modbus"
)

type importLoadReader struct {
	io.ReadCloser
	uri fyne.URI
}

func (r *importLoadReader) URI() fyne.URI { return r.uri }

func TestPointImportThousandRowFiles(t *testing.T) {
	rows := [][]string{{"地址", "名称", "类型"}}
	for i := range 1000 {
		rows = append(rows, []string{fmt.Sprintf("4x%05d", 1+i*60), fmt.Sprintf("点%d", i), "UINT16"})
	}
	var csvData bytes.Buffer
	w := csv.NewWriter(&csvData)
	w.WriteAll(rows)
	if err := w.Error(); err != nil {
		t.Fatal(err)
	}
	for _, file := range []struct {
		name string
		data []byte
	}{
		{"points.csv", csvData.Bytes()},
		{"points.xlsx", makeXLSX(t, rows)},
	} {
		t.Run(file.name, func(t *testing.T) {
			ws := openWS(t, test.NewTempApp(t), false)
			r := &importLoadReader{ReadCloser: io.NopCloser(bytes.NewReader(file.data)), uri: storage.NewFileURI(file.name)}
			locked(func() { ws.startPointImport(r) })
			waitFor(t, 10*time.Second, "1,000-row point import", func() bool { return ws.importTask == nil })
			locked(func() {
				buttons := findButtons(ws.win.Canvas().Overlays().Top(), "应用点表")
				if len(buttons) != 1 {
					t.Fatal("预检应提供应用点表按钮")
				}
				test.Tap(buttons[0])
				if len(ws.points) != 1000 {
					t.Fatalf("expected all 1,000 points to be retained, got %d", len(ws.points))
				}
				p, ok := ws.points.Get(modbus.AreaHoldingRegisters, 59940)
				if !ok || p.Name != "点999" || p.Type != modbus.TypeUint16 {
					t.Errorf("last point was not retained correctly: %+v, found=%v", p, ok)
				}
				if len(ws.windows) > 16 {
					t.Errorf("expected at most 16 automatic windows, got %d", len(ws.windows))
				}
				if report := overlayText(ws); !strings.Contains(report, "未自动建窗") {
					t.Errorf("import report must explain the window limit: %s", report)
				}
			})
		})
	}
}

func TestPointImportPreviewCancelKeepsPoints(t *testing.T) {
	ws := openWS(t, test.NewTempApp(t), false)
	locked(func() {
		ws.setPoints(newPointTable([]point{{Area: modbus.AreaHoldingRegisters, Offset: 20, Type: modbus.TypeUint16, Name: "原点"}}))
		r := &importLoadReader{ReadCloser: io.NopCloser(strings.NewReader("地址,名称,类型\n40031,新点,UINT16\n")), uri: storage.NewFileURI("points.csv")}
		ws.startPointImport(r)
	})
	waitFor(t, 10*time.Second, "预检显示", func() bool { return ws.importTask == nil })
	locked(func() {
		buttons := findButtons(ws.win.Canvas().Overlays().Top(), "取消")
		if len(buttons) != 1 {
			t.Fatal("预检应提供取消按钮")
		}
		test.Tap(buttons[0])
		if p, ok := ws.points.Get(modbus.AreaHoldingRegisters, 20); !ok || p.Name != "原点" || len(ws.points) != 1 {
			t.Fatal("取消预检应保留原点表")
		}
	})
}
