package ui

import (
	"errors"
	"testing"
	"time"

	"fyne.io/fyne/v2/test"
	"modbus-ai-studio/internal/diag"
	"modbus-ai-studio/internal/modbus"
)

func TestChecklistCachedWindowsAndMenu(t *testing.T) {
	ws := openWS(t, test.NewTempApp(t), false)
	locked(func() {
		d := defaultDef()
		d.Start, d.Qty, d.Kind = 0, 1, kindPoint
		d.Function = modbus.FuncReadHoldingRegisters
		ws.setPoints(newPointTable([]point{{Area: d.area(), Offset: 0, Name: "状态", Type: modbus.TypeUint16, Order: modbus.OrderAB, Scale: 1, Enum: map[int]string{1: "开"}}}))
		w := ws.addWindow(d)
		w.mu.Lock()
		w.regs = []uint16{7}
		w.lastOK = time.Now()
		w.err = errors.New("timeout")
		w.mu.Unlock()
		items, scope := ws.checklistSamples(false)
		if len(items) != 1 || items[0].Enum[1] != "开" || items[0].Point.Quality != "timeout" {
			t.Fatalf("%+v", items)
		}
		r := diag.EvaluateChecklist(time.Now(), scope, items, diag.ChecklistOptions{})
		if r.Failed != 1 || r.Rows[0].Value != "" {
			t.Fatal(r)
		}
		ws.addWindow(d)
		all, _ := ws.checklistSamples(true)
		if len(all) <= len(items) {
			t.Fatal("missing second window")
		}
		menuAction(t, ws, "只读现场点检…")()
		top := ws.win.Canvas().Overlays().Top()
		for _, name := range []string{"导出 Markdown", "导出 HTML", "导出 CSV", "重新点检"} {
			if len(findButtons(top, name)) != 1 {
				t.Fatal(name)
			}
		}
		selects := findSelects(top)
		if len(selects) != 1 || len(selects[0].Options) != 4 {
			t.Fatal("missing filters")
		}
		for i := range 4 {
			selects[0].SetSelectedIndex(i)
			findButtons(top, "重新点检")[0].OnTapped()
		}
		if ws.session != nil {
			t.Fatal("checklist opened a connection")
		}
	})
}

func TestChecklistUnchangedRequiresNewPoll(t *testing.T) {
	s := diag.ChecklistSample{LastOK: time.Now(), Point: diag.SnapshotItem{Quality: "ok", RawRegs: []uint16{2}}}
	prev, next := []diag.ChecklistSample{s}, []diag.ChecklistSample{s}
	markUnchanged(next, prev)
	if next[0].Unchanged {
		t.Fatal("same poll")
	}
	next[0].LastOK = s.LastOK.Add(time.Second)
	markUnchanged(next, prev)
	if !next[0].Unchanged {
		t.Fatal("missed equal new sample")
	}
}

func TestChecklistBitIsolation(t *testing.T) {
	now := time.Now()
	sample := func(raw uint16, stamp time.Time) diag.ChecklistSample {
		return diag.ChecklistSample{LastOK: stamp, Point: diag.SnapshotItem{Quality: "ok", DataType: string(modbus.TypeBool), RawRegs: []uint16{raw}, HasNumeric: true, NumericValue: float64(raw & 1)}}
	}
	old := []diag.ChecklistSample{sample(1, now)}
	next := []diag.ChecklistSample{sample(129, now.Add(time.Second))}
	markUnchanged(next, old)
	if !next[0].Unchanged {
		t.Fatal("bit 7 masked stable bit 0")
	}
	next[0] = sample(128, now.Add(time.Second))
	markUnchanged(next, old)
	if next[0].Unchanged {
		t.Fatal("missed bit 0 change")
	}
}

func TestChecklistCoilAndDiscreteSamples(t *testing.T) {
	ws := openWS(t, test.NewTempApp(t), false)
	locked(func() {
		for _, fc := range []modbus.FunctionCode{modbus.FuncReadCoils, modbus.FuncReadDiscreteInputs} {
			d := defaultDef()
			d.Start, d.Qty, d.Function = 10, 2, fc
			w := ws.addWindow(d)
			w.mu.Lock()
			w.regs = []uint16{1, 0}
			w.lastOK = time.Now()
			w.mu.Unlock()
			items, _, _ := w.diagnosticItems()
			if len(items) != 2 || len(items[0].RawRegs) != 1 || items[0].RawRegs[0] != 1 || !items[0].HasNumeric || items[0].NumericValue != 1 || !items[1].HasNumeric || items[1].NumericValue != 0 {
				t.Fatalf("FC %d: %+v", fc, items)
			}
		}
	})
}
