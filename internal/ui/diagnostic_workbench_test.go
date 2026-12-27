package ui

import (
	"context"
	"errors"
	"fyne.io/fyne/v2/test"
	"modbus-ai-studio/internal/modbus"
	"modbus-ai-studio/internal/points"
	"strings"
	"testing"
	"time"
)

func TestWorkbenchSnapshotAndMenu(t *testing.T) {
	ws := openWS(t, test.NewTempApp(t), false)
	locked(func() {
		d := defaultDef()
		d.Start, d.Qty, d.Kind = 0, 3, kindPoint
		d.Function = modbus.FuncReadHoldingRegisters
		ws.setPoints(newPointTable([]point{{Area: modbus.AreaHoldingRegisters, Offset: 0, Name: "温度", Type: modbus.TypeInt32, Order: modbus.OrderABCD, Scale: 0.1}}))
		w := ws.addWindow(d)
		w.mu.Lock()
		w.regs = []uint16{0, 123, 45}
		w.err = errors.New("timeout")
		w.lastOK = time.Now()
		w.mu.Unlock()
		items, _, _ := w.diagnosticItems()
		if len(items) != 2 || items[0].Key.Name != "温度" || items[0].ScaledText != "12.3" || items[0].Quality != "timeout" || items[1].Key.Offset != 2 {
			t.Fatalf("%+v", items)
		}
		menuAction(t, ws, "诊断工作台…")()
		top := ws.win.Canvas().Overlays().Top()
		entries := probeEntries(top)
		if len(entries) != 1 {
			t.Fatalf("search boxes: %d", len(entries))
		}
		export := findButtons(top, "导出对比 CSV")[0]
		entries[0].SetText("missing")
		if !export.Disabled() {
			t.Fatal("empty export enabled")
		}
		for _, q := range []string{"40001", "温度", ""} {
			entries[0].SetText(q)
			if export.Disabled() {
				t.Fatalf("no match for %q", q)
			}
		}
		for _, name := range []string{"采样对比", "重设基准", "复制诊断文本（含原始值）"} {
			b := findButtons(ws.win.Canvas().Overlays().Top(), name)
			if len(b) == 0 {
				t.Fatalf("missing %s", name)
			}
			b[0].OnTapped()
		}
		if !strings.Contains(ws.app.Clipboard().Content(), "超时") {
			t.Error("missing timeout diagnosis")
		}
		clearOverlays(ws)
	})
}

func TestCSVPreviewBlocksInvalidApply(t *testing.T) {
	ws := openWS(t, test.NewTempApp(t), false)
	data := []byte("地址,名称,类型\n40001,A,UINT32\n40002,B,INT16")
	imp, m, err := points.ParseCSVPreview(context.Background(), data, points.CSVDecodeOptions{}, nil)
	if err == nil {
		t.Fatal("missing overlap")
	}
	locked(func() {
		ws.csvPreview("bad.csv", data, imp, m, err)
		top := ws.win.Canvas().Overlays().Top()
		buttons := findButtons(top, "应用点表")
		if len(buttons) != 1 || !buttons[0].Disabled() {
			t.Fatal("invalid table can be applied")
		}
		findButtons(top, "取消")[0].OnTapped()
		if ws.importPreview {
			t.Error("cancel did not release import preview")
		}
	})
}

func TestProbeDraftRoundTrip(t *testing.T) {
	for fc := 1; fc <= 4; fc++ {
		d := defaultDef()
		d.Function = modbus.FunctionCode(fc)
		d.Start, d.Qty = 0, 4
		data, err := probeDraftCSV(d, []int8{1, -1, 0, 1})
		if err != nil {
			t.Fatal(err)
		}
		imp, _, err := points.ParseCSVPreview(context.Background(), data, points.CSVDecodeOptions{}, nil)
		if err != nil || len(imp.Points) != 2 {
			t.Fatalf("FC%d %v %s", fc, err, data)
		}
		for i, p := range imp.Points {
			if p.Area != d.area() || int(p.Offset) != 3*i || p.RW {
				t.Fatalf("FC%d %+v", fc, p)
			}
		}
		if _, err = probeDraftCSV(d, []int8{0, -1}); err == nil {
			t.Fatal("empty scan exported template examples")
		}
	}
}

func TestCSVPreviewApplyAndCancel(t *testing.T) {
	ws := openWS(t, test.NewTempApp(t), false)
	data := []byte("Address;Name;DataType\n40001;温度;INT16")
	imp, m, err := points.ParseCSVPreview(context.Background(), data, points.CSVDecodeOptions{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	locked(func() {
		for _, action := range []string{"取消", "应用点表"} {
			ws.csvPreview("temperature.csv", data, imp, m, nil)
			if len(ws.windows) != 0 {
				t.Fatal("preview changed workspace")
			}
			btn := findButtons(ws.win.Canvas().Overlays().Top(), action)
			if len(btn) != 1 || btn[0].Disabled() {
				t.Fatalf("%s unavailable", action)
			}
			btn[0].OnTapped()
			if ws.importPreview {
				t.Fatal("preview still active")
			}
		}
		if p, ok := ws.points.Get(modbus.AreaHoldingRegisters, 0); !ok || p.Name != "温度" || len(ws.windows) != 1 {
			t.Fatal("point missing after confirmation")
		}
		clearOverlays(ws)
	})
}

func TestDiagnosticWorkbenchPacketIDMatchesWindowAddressAndCount(t *testing.T) {
	ws := openWS(t, test.NewTempApp(t), false)
	now := time.Now()
	locked(func() {
		d1 := defaultDef()
		d1.Slave, d1.Function, d1.Start, d1.Qty = 1, modbus.FuncReadHoldingRegisters, 0, 10
		d2 := defaultDef()
		d2.Slave, d2.Function, d2.Start, d2.Qty = 1, modbus.FuncReadHoldingRegisters, 100, 5
		d3 := defaultDef()
		d3.Slave, d3.Function, d3.Start, d3.Qty = 1, modbus.FuncReadHoldingRegisters, 200, 4

		w1 := ws.addWindow(d1)
		w2 := ws.addWindow(d2)
		w3 := ws.addWindow(d3)

		for _, w := range []*readWindow{w1, w2, w3} {
			w.mu.Lock()
			w.regs = make([]uint16, w.def.Qty)
			w.lastOK = now
			w.mu.Unlock()
		}

		ws.ring.mu.Lock()
		ws.ring.buf[ws.ring.n%len(ws.ring.buf)] = modbus.Packet{
			Time: now, RequestID: 101, Dir: modbus.DirRX, Mode: modbus.ModeTCP,
			Slave: 1, Function: modbus.FuncReadHoldingRegisters, Address: 0, Count: 10, Status: modbus.StatusSuccess,
		}
		ws.ring.n++
		ws.ring.buf[ws.ring.n%len(ws.ring.buf)] = modbus.Packet{
			Time: now.Add(50 * time.Millisecond), RequestID: 102, Dir: modbus.DirRX, Mode: modbus.ModeTCP,
			Slave: 1, Function: modbus.FuncReadHoldingRegisters, Address: 100, Count: 5, Status: modbus.StatusSuccess,
		}
		ws.ring.n++
		ws.ring.mu.Unlock()

		items1, _, _ := w1.diagnosticItems()
		items2, _, _ := w2.diagnosticItems()
		items3, _, _ := w3.diagnosticItems()
		if len(items1) == 0 || items1[0].PacketID != 101 {
			t.Fatalf("window 1 selected wrong packet: got %+v, want PacketID=101", items1)
		}
		if len(items2) == 0 || items2[0].PacketID != 102 {
			t.Fatalf("window 2 selected wrong packet: got %+v, want PacketID=102", items2)
		}
		if len(items3) == 0 || items3[0].PacketID != 0 {
			t.Fatalf("window 3 with no matching address selected wrong packet: got %+v, want PacketID=0", items3)
		}
	})
}
