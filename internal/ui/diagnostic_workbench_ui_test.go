package ui

import (
	"bytes"
	"encoding/csv"
	"image/color"
	"strings"
	"testing"
	"time"

	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"

	"modbus-ai-studio/internal/diag"
)

func TestChangeHighlightAdapterDecayAndPalette(t *testing.T) {
	test.NewTempApp(t)

	t0 := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	key := diag.PointKey{SlaveID: 1, Area: "holding", Offset: 0, Name: "供水温度"}

	var repaintCount int
	var lastStates []diag.CellHighlightState
	var adapter *ChangeHighlightAdapter
	var initialFill, midFill, afterFill color.NRGBA

	locked(func() {
		adapter = NewChangeHighlightAdapter(
			diag.NewChangeTracker(diag.ChangeTrackerOptions{DecayDuration: 3 * time.Second}),
			false,
			func(states []diag.CellHighlightState) {
				repaintCount++
				lastStates = states
			},
		)

		adapter.ObserveSample(diag.PointSample{Key: key, NumericValue: 40, HasNumeric: true, ScaledText: "40", ObservedAt: t0})
		adapter.ObserveSample(diag.PointSample{Key: key, NumericValue: 42, HasNumeric: true, ScaledText: "42", ObservedAt: t0.Add(100 * time.Millisecond)})

		adapter.TickAt(t0.Add(200 * time.Millisecond))
		initialFill = adapter.FillForKey(key)

		adapter.TickAt(t0.Add(1600 * time.Millisecond))
		midFill = adapter.FillForKey(key)

		adapter.TickAt(t0.Add(3500 * time.Millisecond))
		afterFill = adapter.FillForKey(key)
	})

	if repaintCount != 3 || len(lastStates) != 0 {
		t.Fatalf("expected 3 repaints and 0 remaining active states, got count=%d len=%d", repaintCount, len(lastStates))
	}
	if initialFill.A == 0 || midFill.A == 0 || midFill.A >= initialFill.A {
		t.Fatalf("expected decaying alpha across ticks, got initial=%v mid=%v", initialFill, midFill)
	}
	if afterFill.A != 0 {
		t.Fatalf("expected transparent fill after decay, got %v", afterFill)
	}
}

func TestMergedDiagnosticWorkbenchPanelSubViewsAndExport(t *testing.T) {
	test.NewTempApp(t)

	store := diag.NewSnapshotStore(10)
	t0 := time.Date(2026, 12, 18, 9, 10, 0, 0, time.UTC)
	k1 := diag.PointKey{SlaveID: 1, Area: "holding", Offset: 1, Name: "回水温度"}
	k2 := diag.PointKey{SlaveID: 1, Area: "holding", Offset: 2, Name: "供水压力"}

	s1 := store.Capture("基线", diag.SnapshotSourceManual, []diag.SnapshotItem{
		{Key: k1, RawRegs: []uint16{0x0190}, ScaledText: "40.0", NumericValue: 40.0, HasNumeric: true, Unit: "℃"},
		{Key: k2, RawRegs: []uint16{0x0001}, ScaledText: "1.0", NumericValue: 1.0, HasNumeric: true, Quality: "bad"},
	}, t0)
	_ = store.SetBaseline(s1.ID)
	store.Capture("当前", diag.SnapshotSourceManual, []diag.SnapshotItem{
		{Key: k1, RawRegs: []uint16{0x01AE}, ScaledText: "43.0", NumericValue: 43.0, HasNumeric: true, Unit: "℃", PacketID: 55},
		{Key: k2, RawRegs: []uint16{0x0001}, ScaledText: "1.0", NumericValue: 1.0, HasNumeric: true, Quality: "bad"},
	}, t0.Add(time.Minute))

	var (
		exported         []byte
		rows             []diag.SnapshotDiffRow
		faultRows        []diag.SnapshotDiffRow
		sentBundle       diag.DiagnosticBundle
		sentText         string
		snapshotSubView  WorkbenchSubView
		subView          WorkbenchSubView
		diffRowsLen      int
		faultRowsLen     int
		initExportHidden bool
		initAIHidden     bool
		readyAIShown     bool
		diffExportShown  bool
		emptyFilterHid   bool
	)

	locked(func() {
		panel := NewDiagnosticWorkbenchPanel(
			store,
			nil,
			nil,
			func(data []byte) { exported = append([]byte(nil), data...) },
			func(b diag.DiagnosticBundle, text string) { sentBundle = b; sentText = text },
			nil,
		)

		initExportHidden = !panel.exportBtn.Visible()
		initAIHidden = !panel.sendAIBtn.Visible()

		bundle := diag.BuildDiagnosticBundle(diag.BundleBuildInput{
			Point: diag.SnapshotItem{
				Key:        diag.PointKey{SlaveID: 1, Area: "holding", Offset: 0, Name: "供温"},
				DataType:   "UINT16",
				ScaledText: "95.0",
				Quality:    "ok",
				PacketID:   301,
			},
			RuleInput: diag.PointDiagnosticInput{
				HasMax:      true,
				MaxVal:      85.0,
				HasCurrNum:  true,
				CurrNumeric: 95.0,
			},
		})
		panel.SetBundle(bundle)
		readyAIShown = panel.sendAIBtn.Visible()

		// Switch to snapshot diff sub-view, verify full & status-filtered rows
		panel.SetSubView(SubViewSnapshot)
		snapshotSubView = panel.SubView()
		rows = panel.DiffRows()
		diffRowsLen = len(rows)
		diffExportShown = panel.exportBtn.Visible()

		panel.filterSel.SetSelected("异常")
		faultRows = panel.DiffRows()
		faultRowsLen = len(faultRows)

		panel.filterSel.SetSelected("新增")
		emptyFilterHid = !panel.exportBtn.Visible()

		panel.filterSel.SetSelected("全部")
		if len(panel.DiffRows()) > 0 {
			test.Tap(panel.exportBtn)
		}

		// Switch to AI bundle sub-view and send
		panel.SetSubView(SubViewBundle)
		subView = panel.SubView()
		test.Tap(panel.sendAIBtn)
	})

	if !initExportHidden || !initAIHidden {
		t.Fatalf("expected exportBtn and sendAIBtn hidden initially, got exportHidden=%v aiHidden=%v", initExportHidden, initAIHidden)
	}
	if !readyAIShown {
		t.Fatal("expected sendAIBtn to be shown after SetBundle")
	}
	if !diffExportShown {
		t.Fatal("expected exportBtn to be shown when diff rows are non-empty")
	}
	if !emptyFilterHid {
		t.Fatal("expected exportBtn to be hidden when filtered diff rows are empty")
	}
	if snapshotSubView != SubViewSnapshot {
		t.Fatalf("expected snapshot subView %s, got %s", SubViewSnapshot, snapshotSubView)
	}
	if subView != SubViewBundle {
		t.Fatalf("expected final subView %s, got %s", SubViewBundle, subView)
	}
	if diffRowsLen != 2 {
		t.Fatalf("expected 2 diff rows (modified + faulted), got %+v", rows)
	}
	if faultRowsLen != 1 || faultRows[0].Status != diag.DiffFaulted {
		t.Fatalf("expected 1 faulted row under status filter, got %+v", faultRows)
	}
	if !bytes.HasPrefix(exported, []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatal("expected UTF-8 BOM prefix on exported diff CSV")
	}
	r := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(exported, []byte{0xEF, 0xBB, 0xBF})))
	records, err := r.ReadAll()
	if err != nil || len(records) != 3 {
		t.Fatalf("unexpected diff CSV parse result: records=%+v err=%v", records, err)
	}
	if sentBundle.Target.Name != "供温" || !strings.Contains(sentText, "VALUE_ABOVE_MAX") {
		t.Fatalf("unexpected AI handoff bundle/text: bundle=%+v text=%s", sentBundle, sentText)
	}
}

func TestLayoutPresetControllerSingleDockTab(t *testing.T) {
	test.NewTempApp(t)

	var (
		lastSpec LayoutPresetSpec
		subView  WorkbenchSubView
		active   bool
	)

	locked(func() {
		panel := NewDiagnosticWorkbenchPanel(nil, nil, nil, nil, nil, nil)
		diagTab := container.NewTabItem("诊断台", panel.Object())
		probeTab := container.NewTabItem("检测寄存器", widget.NewLabel("probe"))
		tabs := container.NewDocTabs(probeTab, diagTab)
		split := container.NewVSplit(widget.NewLabel("main"), tabs)

		ctrl := NewLayoutPresetController(split, tabs, diagTab, panel, func(spec LayoutPresetSpec) {
			lastSpec = spec
		})

		if _, err := ctrl.ApplyShortcut("2"); err != nil {
			t.Fatalf("ApplyShortcut(2) failed: %v", err)
		}
		subView = panel.SubView()
		active = panel.active

		ctrl.Apply(LayoutPresetCompare)
		if panel.SubView() != SubViewSnapshot {
			t.Fatalf("expected snapshot sub-view on compare preset, got %s", panel.SubView())
		}

		ctrl.Apply(LayoutPresetInspect)
	})

	if lastSpec.Preset != LayoutPresetInspect || lastSpec.DockVisible {
		t.Fatalf("expected inspect preset with hidden dock, got %+v", lastSpec)
	}
	if subView != SubViewRules || !active {
		t.Fatalf("expected troubleshoot preset to select rules sub-view and activate panel, got subView=%s active=%v", subView, active)
	}
}

func TestWorkspaceDiagnosticWorkbenchPresetsAndHighlightWiring(t *testing.T) {
	ws := openWS(t, test.NewTempApp(t), false)

	var (
		troubleshootActive bool
		troubleshootView   WorkbenchSubView
		compareView        WorkbenchSubView
		inspectDockVisible bool
		inspectActive      bool
		highlightFill      color.NRGBA
	)

	locked(func() {
		w := ws.addWindow(defaultDef())
		now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)

		w.mu.Lock()
		w.tx = 1
		w.regs = []uint16{10, 20, 30, 40, 50, 60, 70, 80, 90, 100}
		w.lastOK = now
		w.mu.Unlock()
		w.observeHighlights(now)

		w.mu.Lock()
		w.tx = 2
		w.regs[0] = 25
		w.lastOK = now.Add(200 * time.Millisecond)
		w.mu.Unlock()
		w.observeHighlights(now.Add(200 * time.Millisecond))

		ws.highlight.TickAt(now.Add(250 * time.Millisecond))
		highlightFill = ws.highlight.FillForKey(w.pointKeyAt(0))

		ws.presets.Apply(LayoutPresetTroubleshoot)
		troubleshootActive = ws.diagPanel.active
		troubleshootView = ws.diagPanel.SubView()
		if ws.tabs.Selected() != ws.diagTab || ws.activeTraffic() != nil {
			t.Fatal("expected troubleshoot preset to select diagnostic workbench tab")
		}

		ws.presets.Apply(LayoutPresetCompare)
		compareView = ws.diagPanel.SubView()

		ws.presets.Apply(LayoutPresetInspect)
		inspectDockVisible = ws.detailsSplit.Visible()
		inspectActive = ws.diagPanel.active
	})

	if highlightFill.A == 0 {
		t.Fatalf("expected active highlight fill after register change, got %v", highlightFill)
	}
	if !troubleshootActive || troubleshootView != SubViewRules {
		t.Fatalf("expected active rules sub-view on troubleshoot preset, got active=%v view=%s", troubleshootActive, troubleshootView)
	}
	if compareView != SubViewSnapshot {
		t.Fatalf("expected snapshot sub-view on compare preset, got %s", compareView)
	}
	if inspectDockVisible || inspectActive {
		t.Fatalf("expected inspect preset to hide dock and pause workbench, got dockVisible=%v active=%v", inspectDockVisible, inspectActive)
	}
}
