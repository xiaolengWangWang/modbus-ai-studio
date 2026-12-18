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

func TestSnapshotDiffPanelCaptureFilterAndExport(t *testing.T) {
	test.NewTempApp(t)

	store := diag.NewSnapshotStore(10)
	t0 := time.Date(2026, 12, 18, 9, 10, 0, 0, time.UTC)
	k1 := diag.PointKey{SlaveID: 1, Area: "holding", Offset: 1, Name: "回水温度"}

	s1 := store.Capture("基线", diag.SnapshotSourceManual, []diag.SnapshotItem{
		{Key: k1, RawRegs: []uint16{0x0190}, ScaledText: "40.0", NumericValue: 40.0, HasNumeric: true, Unit: "℃"},
	}, t0)
	_ = store.SetBaseline(s1.ID)
	store.Capture("当前", diag.SnapshotSourceManual, []diag.SnapshotItem{
		{Key: k1, RawRegs: []uint16{0x01AE}, ScaledText: "43.0", NumericValue: 43.0, HasNumeric: true, Unit: "℃", PacketID: 55},
	}, t0.Add(time.Minute))

	var exported []byte
	var rows []diag.SnapshotDiffRow
	var exportDisabled bool

	locked(func() {
		panel := NewSnapshotDiffPanel(store, nil, nil, func(data []byte) {
			exported = append([]byte(nil), data...)
		})
		exportDisabled = panel.exportBtn.Disabled()
		rows = panel.Rows()
		if !exportDisabled {
			test.Tap(panel.exportBtn)
		}
	})

	if exportDisabled || len(rows) != 1 || rows[0].Status != diag.DiffModified {
		t.Fatalf("unexpected diff panel rows: disabled=%v rows=%+v", exportDisabled, rows)
	}
	if !bytes.HasPrefix(exported, []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatal("expected UTF-8 BOM prefix on exported diff CSV")
	}
	r := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(exported, []byte{0xEF, 0xBB, 0xBF})))
	records, err := r.ReadAll()
	if err != nil || len(records) != 2 {
		t.Fatalf("unexpected diff CSV parse result: records=%+v err=%v", records, err)
	}
}

func TestDiagnosticWorkbenchPanelAndLayoutPresetController(t *testing.T) {
	test.NewTempApp(t)

	var (
		sentBundle diag.DiagnosticBundle
		sentText   string
		copiedText string
		lastPreset LayoutPreset
		dockVis    bool
		selectedID string
	)

	locked(func() {
		diagTab := container.NewTabItem("诊断台", nil)
		snapTab := container.NewTabItem("快照对比", nil)
		tabs := container.NewDocTabs(diagTab, snapTab)
		split := container.NewVSplit(tabs, tabs)

		ctrl := NewLayoutPresetController(split, tabs, diagTab, snapTab, func(spec LayoutPresetSpec) {
			lastPreset = spec.Preset
			dockVis = spec.DockVisible
		})

		panel := NewDiagnosticWorkbenchPanel(
			func(b diag.DiagnosticBundle, text string) {
				sentBundle = b
				sentText = text
			},
			func(text string) {
				copiedText = text
			},
		)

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
		test.Tap(panel.copyBtn)
		test.Tap(panel.sendAIBtn)

		if _, err := ctrl.ApplyShortcut("2"); err != nil {
			t.Fatalf("ApplyShortcut(2) failed: %v", err)
		}
		if tabs.Selected() == diagTab {
			selectedID = "diag"
		}
	})

	if sentBundle.Target.Name != "供温" || !strings.Contains(sentText, "VALUE_ABOVE_MAX") {
		t.Fatalf("unexpected AI handoff bundle/text: bundle=%+v text=%s", sentBundle, sentText)
	}
	if !strings.Contains(copiedText, "供温") {
		t.Fatalf("expected copied text to contain target point name, got %q", copiedText)
	}
	if lastPreset != LayoutPresetTroubleshoot || !dockVis || selectedID != "diag" {
		t.Fatalf("unexpected layout preset state: preset=%s dockVis=%v selected=%s", lastPreset, dockVis, selectedID)
	}
}
