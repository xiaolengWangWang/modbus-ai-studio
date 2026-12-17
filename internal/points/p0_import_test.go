package points

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

type p0SpanItem struct {
	line    int
	slaveID uint8
	region  string
	name    string
	start   uint32
	span    uint32
}

type p0RowDiagnostic struct {
	line        int
	name        string
	address     string
	severity    string // "error" | "warning"
	field       string
	message     string
	overlapLine int
}

func p0DetectDelimiter(sample string) rune {
	candidates := []rune{',', ';', '\t'}
	lines := strings.Split(strings.ReplaceAll(sample, "\r\n", "\n"), "\n")
	var dataLines []string
	for _, raw := range lines {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		dataLines = append(dataLines, trimmed)
		if len(dataLines) >= 5 {
			break
		}
	}
	if len(dataLines) == 0 {
		return ','
	}

	bestRune := ','
	bestScore := -1
	for _, sep := range candidates {
		headerCols := strings.Count(dataLines[0], string(sep))
		if headerCols == 0 {
			continue
		}
		score := headerCols * 10
		for _, line := range dataLines[1:] {
			if strings.Count(line, string(sep)) == headerCols {
				score += 5
			}
		}
		if score > bestScore {
			bestScore = score
			bestRune = sep
		}
	}
	return bestRune
}

func p0DetectRegisterOverlaps(items []p0SpanItem) []p0RowDiagnostic {
	var diags []p0RowDiagnostic
	for i := 0; i < len(items); i++ {
		for j := i + 1; j < len(items); j++ {
			a, b := items[i], items[j]
			if a.slaveID != b.slaveID || a.region != b.region {
				continue
			}
			aEnd := a.start + a.span
			bEnd := b.start + b.span
			if a.start < bEnd && b.start < aEnd {
				diags = append(diags, p0RowDiagnostic{
					line:        b.line,
					name:        b.name,
					address:     fmt.Sprintf("%d", b.start),
					severity:    "warning",
					field:       "address",
					message:     fmt.Sprintf("寄存器区间 [%d,%d) 与第 %d 行(%s)重叠", b.start, bEnd, a.line, a.name),
					overlapLine: a.line,
				})
			}
		}
	}
	return diags
}

func p0FormatErrorReportCSV(diags []p0RowDiagnostic) ([]byte, error) {
	var buf bytes.Buffer
	// UTF-8 BOM for direct opening in Excel on Windows
	buf.Write([]byte{0xEF, 0xBB, 0xBF})
	w := csv.NewWriter(&buf)
	if err := w.Write([]string{"行号", "点位名称", "原始地址", "级别", "字段", "原因"}); err != nil {
		return nil, err
	}
	for _, d := range diags {
		row := []string{
			fmt.Sprintf("%d", d.line),
			d.name,
			d.address,
			d.severity,
			d.field,
			d.message,
		}
		if err := w.Write(row); err != nil {
			return nil, err
		}
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func TestP0CSVDelimiterAndBOMHandling(t *testing.T) {
	raw := "\xEF\xBB\xBF# 注释行\r\n名称;地址;类型\r\n一网供温;40001;FLOAT32\r\n一网回温;40003;FLOAT32\r\n"
	cleaned := strings.TrimPrefix(raw, "\xEF\xBB\xBF")
	if !utf8.ValidString(cleaned) {
		t.Fatalf("expected valid utf-8 string")
	}
	sep := p0DetectDelimiter(cleaned)
	if sep != ';' {
		t.Fatalf("expected delimiter ';', got %q", sep)
	}

	tabSample := "name\taddress\ttype\nsupply_temp\t40001\tFLOAT32\n"
	if got := p0DetectDelimiter(tabSample); got != '\t' {
		t.Fatalf("expected delimiter '\\t', got %q", got)
	}
}

func TestP0RegisterSpanOverlapDetection(t *testing.T) {
	items := []p0SpanItem{
		{line: 2, slaveID: 1, region: "holding", name: "一网供温", start: 100, span: 2},
		{line: 3, slaveID: 1, region: "holding", name: "一网回温", start: 101, span: 2}, // overlaps line 2
		{line: 4, slaveID: 1, region: "holding", name: "补水压力", start: 105, span: 1},
		{line: 5, slaveID: 2, region: "holding", name: "二号站供温", start: 100, span: 2}, // different slaveID
	}

	diags := p0DetectRegisterOverlaps(items)
	if len(diags) != 1 {
		t.Fatalf("expected 1 overlap warning, got %d (%+v)", len(diags), diags)
	}
	if diags[0].line != 3 || diags[0].overlapLine != 2 || diags[0].severity != "warning" {
		t.Fatalf("unexpected overlap diagnostic: %+v", diags[0])
	}
}

func TestP0ErrorReportCSVExport(t *testing.T) {
	diags := []p0RowDiagnostic{
		{line: 3, name: "一网回温", address: "40102", severity: "warning", field: "address", message: "与第 2 行寄存器重叠", overlapLine: 2},
		{line: 7, name: "阀门开度", address: "bad", severity: "error", field: "address", message: "非法地址格式"},
	}

	out, err := p0FormatErrorReportCSV(diags)
	if err != nil {
		t.Fatalf("format error report csv failed: %v", err)
	}
	if !bytes.HasPrefix(out, []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatalf("expected UTF-8 BOM prefix")
	}

	r := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(out, []byte{0xEF, 0xBB, 0xBF})))
	records, err := r.ReadAll()
	if err != nil {
		t.Fatalf("parse exported csv failed: %v", err)
	}
	if len(records) != 3 {
		t.Fatalf("expected 3 rows (header + 2 diagnostics), got %d", len(records))
	}
	if records[1][0] != "3" || records[1][3] != "warning" || records[2][0] != "7" || records[2][3] != "error" {
		t.Fatalf("unexpected csv rows: %+v", records)
	}
}
