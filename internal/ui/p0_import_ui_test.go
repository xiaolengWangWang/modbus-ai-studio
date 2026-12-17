package ui

import (
	"bytes"
	"encoding/csv"
	"strings"
	"testing"

	"fyne.io/fyne/v2/test"

	"modbus-ai-studio/internal/points"
)

func TestP0ImportPanelEncodingAndDelimiterOptions(t *testing.T) {
	test.NewTempApp(t)

	var lastOpts points.CSVDecodeOptions
	calls := 0
	panel := NewP0ImportDiagnosticPanel(func(opts points.CSVDecodeOptions) {
		calls++
		lastOpts = opts
	}, nil)

	if panel.Object() == nil {
		t.Fatal("expected non-nil panel canvas object")
	}
	if calls != 0 {
		t.Fatalf("expected 0 option callbacks during init, got %d", calls)
	}

	panel.encSelect.SetSelected(p0EncodingOptGB18030)
	if calls != 1 || lastOpts.Encoding != "gb18030" || lastOpts.Separator != 0 {
		t.Fatalf("unexpected options after encoding select: calls=%d opts=%+v", calls, lastOpts)
	}

	panel.sepSelect.SetSelected(p0SepOptSemi)
	if calls != 2 || lastOpts.Encoding != "gb18030" || lastOpts.Separator != ';' {
		t.Fatalf("unexpected options after separator select: calls=%d opts=%+v", calls, lastOpts)
	}

	panel.SetDecodeResult(points.CSVDecodeResult{
		Encoding:           "gb18030",
		Separator:          ';',
		HasReplacementChar: true,
	})
	if !strings.Contains(panel.metaLbl.Text, "gb18030") || !strings.Contains(panel.metaLbl.Text, "分号") || !strings.Contains(panel.metaLbl.Text, "切换编码") {
		t.Fatalf("unexpected decode metadata label: %q", panel.metaLbl.Text)
	}
}

func TestP0ImportPanelDiagnosticsFilterAndSummary(t *testing.T) {
	test.NewTempApp(t)

	panel := NewP0ImportDiagnosticPanel(nil, nil)
	if !panel.exportBtn.Disabled() {
		t.Fatal("export button must be disabled when there are no diagnostics")
	}

	diags := []points.ImportRowDiagnostic{
		{Line: 3, Name: "一网回温", Address: "40102", Severity: points.ImportSeverityWarning, Field: "address", Message: "与第 2 行寄存器重叠", OverlapLine: 2},
		{Line: 5, Name: "补水压力", Address: "bad", Severity: points.ImportSeverityError, Field: "address", Message: "非法地址格式"},
		{Line: 8, Name: "循环泵频率", Address: "40106", Severity: points.ImportSeverityWarning, Field: "address", Message: "与第 7 行寄存器重叠", OverlapLine: 7},
	}
	panel.SetDiagnostics(diags)

	if panel.exportBtn.Disabled() {
		t.Fatal("export button must be enabled when diagnostics are present")
	}
	if len(panel.FilteredDiagnostics()) != 3 {
		t.Fatalf("expected 3 diagnostics under All filter, got %d", len(panel.FilteredDiagnostics()))
	}
	if !strings.Contains(panel.summaryLbl.Text, "错误 1 条") || !strings.Contains(panel.summaryLbl.Text, "预警 2 条") {
		t.Fatalf("unexpected summary text: %q", panel.summaryLbl.Text)
	}

	panel.filterSel.SetSelected(p0FilterError)
	if got := panel.FilteredDiagnostics(); len(got) != 1 || got[0].Line != 5 {
		t.Fatalf("expected only line 5 under Error filter, got %+v", got)
	}

	panel.filterSel.SetSelected(p0FilterWarning)
	if got := panel.FilteredDiagnostics(); len(got) != 2 || got[0].Line != 3 || got[1].Line != 8 {
		t.Fatalf("expected lines 3 and 8 under Warning filter, got %+v", got)
	}

	panel.SetDiagnostics(nil)
	if !panel.exportBtn.Disabled() || len(panel.FilteredDiagnostics()) != 0 {
		t.Fatal("clearing diagnostics must reset list and disable export button")
	}
}

func TestP0ImportPanelExportCSV(t *testing.T) {
	test.NewTempApp(t)

	var exported []byte
	panel := NewP0ImportDiagnosticPanel(nil, func(data []byte) {
		exported = append([]byte(nil), data...)
	})

	panel.SetDiagnostics([]points.ImportRowDiagnostic{
		{Line: 4, Name: "二网供温", Address: "40002", Severity: points.ImportSeverityWarning, Field: "address", Message: "与第 3 行重叠", OverlapLine: 3},
		{Line: 9, Name: "阀门开度", Address: "999999", Severity: points.ImportSeverityError, Field: "address", Message: "地址越界"},
	})

	test.Tap(panel.exportBtn)
	if len(exported) == 0 {
		t.Fatal("expected CSV bytes from export button tap")
	}
	if !bytes.HasPrefix(exported, []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatal("expected UTF-8 BOM prefix on exported diagnostics CSV")
	}

	r := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(exported, []byte{0xEF, 0xBB, 0xBF})))
	rows, err := r.ReadAll()
	if err != nil {
		t.Fatalf("failed to parse exported CSV: %v", err)
	}
	if len(rows) != 3 {
		t.Fatalf("expected header + 2 diagnostic rows, got %d", len(rows))
	}
	if rows[1][0] != "4" || rows[1][3] != points.ImportSeverityWarning || rows[2][0] != "9" || rows[2][3] != points.ImportSeverityError {
		t.Fatalf("unexpected exported CSV rows: %+v", rows)
	}
}
