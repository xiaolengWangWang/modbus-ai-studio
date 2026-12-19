package ui

import (
	"strings"
	"testing"

	"fyne.io/fyne/v2/test"

	"modbus-ai-studio/internal/modbus"
	"modbus-ai-studio/internal/points"
)

func TestImportStrategyBarSelectionAndHints(t *testing.T) {
	_ = test.NewTempApp(t)
	bar := newImportStrategyBar(5)

	if got := bar.strategy(); got != points.ImportStrategyReplace {
		t.Fatalf("expected default strategy replace, got %q", got)
	}
	if !strings.Contains(bar.hint.Text, "已有 5 个点") {
		t.Fatalf("expected existing count in replace hint, got %q", bar.hint.Text)
	}

	bar.sel.SetSelected(importStrategyOptAppend)
	if got := bar.strategy(); got != points.ImportStrategyAppend {
		t.Fatalf("expected append strategy, got %q", got)
	}
	if !strings.Contains(bar.hint.Text, "保留原有点位") {
		t.Fatalf("expected append hint, got %q", bar.hint.Text)
	}

	bar.sel.SetSelected(importStrategyOptNewWindow)
	if got := bar.strategy(); got != points.ImportStrategyNewWindow {
		t.Fatalf("expected new_window strategy, got %q", got)
	}
	if !strings.Contains(bar.hint.Text, "独立主窗口") {
		t.Fatalf("expected new window hint, got %q", bar.hint.Text)
	}
}

func TestApplyImportWithStrategyAppend(t *testing.T) {
	ws := openWS(t, test.NewTempApp(t), false)
	locked(func() {
		for len(ws.windows) > 0 {
			ws.removeWindow(ws.windows[0])
		}
		base := defaultDef()
		base.Slave, base.Start, base.Qty = 5, 0, 4
		ws.addWindow(base)
		ws.setPoints(newPointTable([]point{
			{Area: modbus.AreaHoldingRegisters, Offset: 0, Type: modbus.TypeFloat32, Name: "一网供温", Scale: 1},
			{Area: modbus.AreaHoldingRegisters, Offset: 2, Type: modbus.TypeFloat32, Name: "一网回温", Scale: 1},
		}))

		imp := pointImport{
			Format: "CSV 点表",
			Points: []point{
				{Area: modbus.AreaHoldingRegisters, Offset: 0, Type: modbus.TypeFloat32, Name: "一网供温(校准)", Scale: 0.1},
				{Area: modbus.AreaHoldingRegisters, Offset: 100, Type: modbus.TypeUint16, Name: "补水压力", Scale: 0.01},
			},
		}
		target, msg := ws.applyImportWithStrategy(imp, points.ImportStrategyAppend)
		if target != ws {
			t.Fatalf("append strategy should target current workspace")
		}
		if len(ws.points) != 3 {
			t.Fatalf("expected 3 merged points, got %d", len(ws.points))
		}
		if p, ok := ws.points[ptKey{Area: modbus.AreaHoldingRegisters, Offset: 0}]; !ok || p.Name != "一网供温(校准)" {
			t.Fatalf("colliding point should be updated, got %+v ok=%v", p, ok)
		}
		if _, ok := ws.points[ptKey{Area: modbus.AreaHoldingRegisters, Offset: 2}]; !ok {
			t.Fatalf("existing non-colliding point should be preserved")
		}
		if _, ok := ws.points[ptKey{Area: modbus.AreaHoldingRegisters, Offset: 100}]; !ok {
			t.Fatalf("new point should be added")
		}
		if !strings.Contains(msg, "追加合并") {
			t.Fatalf("expected append strategy summary in result message, got: %s", msg)
		}
		if len(ws.windows) != 2 || ws.windows[1].def.Slave != 5 {
			t.Fatalf("expected new read window inheriting slave 5, got %d windows", len(ws.windows))
		}
	})
}

func TestApplyImportWithStrategyNewWindow(t *testing.T) {
	ws := openWS(t, test.NewTempApp(t), false)
	var opened *Workspace
	locked(func() {
		ws.targetIP.SetText("192.168.10.20")
		ws.targetPort.SetText("1502")
		ws.setReadOnly(true)
		ws.setPoints(newPointTable([]point{
			{Area: modbus.AreaHoldingRegisters, Offset: 0, Type: modbus.TypeUint16, Name: "原窗口点位"},
		}))
		origWinCount := len(ws.windows)

		imp := pointImport{
			Format: "CSV 点表",
			Points: []point{
				{Area: modbus.AreaHoldingRegisters, Offset: 10, Type: modbus.TypeFloat32, Name: "新窗口点位"},
			},
		}
		var msg string
		opened, msg = ws.applyImportWithStrategy(imp, points.ImportStrategyNewWindow)
		if opened == nil || opened == ws {
			t.Fatalf("new_window strategy must open a distinct workspace")
		}
		if len(ws.points) != 1 || len(ws.windows) != origWinCount {
			t.Fatalf("original workspace must remain unchanged: points=%d windows=%d", len(ws.points), len(ws.windows))
		}
		if len(opened.points) != 1 {
			t.Fatalf("new workspace should hold 1 imported point, got %d", len(opened.points))
		}
		if _, ok := opened.points[ptKey{Area: modbus.AreaHoldingRegisters, Offset: 10}]; !ok {
			t.Fatalf("new workspace missing imported point at offset 10")
		}
		if opened.targetIP.Text != "192.168.10.20" || opened.targetPort.Text != "1502" || !opened.readOnly {
			t.Fatalf("new workspace did not inherit connection settings: ip=%q port=%q ro=%v",
				opened.targetIP.Text, opened.targetPort.Text, opened.readOnly)
		}
		if !strings.Contains(msg, "新窗口") {
			t.Fatalf("expected new-window notice in result message, got: %s", msg)
		}
	})
	if opened != nil {
		t.Cleanup(func() {
			opened.stop()
			opened.win.Close()
		})
	}
}
