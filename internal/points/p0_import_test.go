package points

import (
	"bytes"
	"encoding/csv"
	"strings"
	"testing"

	"golang.org/x/text/encoding/simplifiedchinese"
)

func TestDecodeCSVBytesUTF8BOMAndDelimiter(t *testing.T) {
	raw := []byte("\xEF\xBB\xBF# 注释行\r\n名称;地址;类型\r\n\"一网;供温\";40001;FLOAT32\r\n一网回温;40003;FLOAT32\r\n")
	res, err := DecodeCSVBytes(raw, CSVDecodeOptions{})
	if err != nil {
		t.Fatalf("DecodeCSVBytes failed: %v", err)
	}
	if !res.HasBOM || res.Encoding != "utf-8" || res.Separator != ';' || res.HasReplacementChar {
		t.Fatalf("unexpected decode result: %+v", res)
	}
	if !strings.Contains(res.Text, "一网;供温") {
		t.Fatalf("expected decoded chinese content, got %q", res.Text)
	}
}

func TestDecodeCSVBytesGB18030AutoAndOverride(t *testing.T) {
	src := "名称\t地址\t类型\n二网供水温度\t40010\tFLOAT32\n"
	gbkBytes, err := simplifiedchinese.GB18030.NewEncoder().Bytes([]byte(src))
	if err != nil {
		t.Fatalf("encode gb18030 failed: %v", err)
	}

	autoRes, err := DecodeCSVBytes(gbkBytes, CSVDecodeOptions{})
	if err != nil {
		t.Fatalf("auto decode gb18030 failed: %v", err)
	}
	if autoRes.Encoding != "gb18030" || autoRes.Separator != '\t' {
		t.Fatalf("unexpected auto gb18030 result: %+v", autoRes)
	}
	if !strings.Contains(autoRes.Text, "二网供水温度") {
		t.Fatalf("expected chinese point name, got %q", autoRes.Text)
	}

	if _, err := DecodeCSVBytes(gbkBytes, CSVDecodeOptions{Encoding: "utf-8"}); err == nil {
		t.Fatalf("expected error when forcing utf-8 on gb18030 bytes")
	}

	overrideRes, err := DecodeCSVBytes(gbkBytes, CSVDecodeOptions{Encoding: "gbk", Separator: ';'})
	if err != nil {
		t.Fatalf("override gbk failed: %v", err)
	}
	if overrideRes.Encoding != "gb18030" || overrideRes.Separator != ';' {
		t.Fatalf("unexpected override result: %+v", overrideRes)
	}
}

func TestRegisterSpanForDataType(t *testing.T) {
	if got := RegisterSpanForDataType("FLOAT32", 0); got != 2 {
		t.Fatalf("FLOAT32 span = %d, want 2", got)
	}
	if got := RegisterSpanForDataType("INT64", 0); got != 4 {
		t.Fatalf("INT64 span = %d, want 4", got)
	}
	if got := RegisterSpanForDataType("ASCII", 5); got != 3 {
		t.Fatalf("ASCII(5) span = %d, want 3", got)
	}
	if got := RegisterSpanForDataType("UINT16", 0); got != 1 {
		t.Fatalf("UINT16 span = %d, want 1", got)
	}
}

func TestDetectRegisterSpanOverlaps(t *testing.T) {
	items := []RegisterSpanItem{
		{Line: 2, SlaveID: 1, Region: "holding", Name: "一网供温", Start: 100, Span: RegisterSpanForDataType("FLOAT32", 0)},
		{Line: 3, SlaveID: 1, Region: "holding", Name: "一网回温", Start: 101, Span: RegisterSpanForDataType("FLOAT32", 0)}, // overlaps line 2
		{Line: 4, SlaveID: 1, Region: "holding", Name: "补水压力", Start: 105, Span: RegisterSpanForDataType("UINT16", 0)},
		{Line: 5, SlaveID: 2, Region: "holding", Name: "二号站供温", Start: 100, Span: RegisterSpanForDataType("FLOAT32", 0)}, // different slaveID
		{Line: 6, SlaveID: 1, Region: "input", Name: "输入寄存器温", Start: 100, Span: RegisterSpanForDataType("FLOAT32", 0)},   // different region
	}

	diags := DetectRegisterSpanOverlaps(items)
	if len(diags) != 1 {
		t.Fatalf("expected 1 overlap warning, got %d (%+v)", len(diags), diags)
	}
	if diags[0].Line != 3 || diags[0].OverlapLine != 2 || diags[0].Severity != ImportSeverityWarning {
		t.Fatalf("unexpected overlap diagnostic: %+v", diags[0])
	}
}

func TestFormatImportDiagnosticsCSV(t *testing.T) {
	diags := []ImportRowDiagnostic{
		{Line: 3, Name: "一网回温", Address: "40102", Severity: ImportSeverityWarning, Field: "address", Message: "与第 2 行寄存器重叠", OverlapLine: 2},
		{Line: 7, Name: "阀门开度", Address: "bad", Severity: ImportSeverityError, Field: "address", Message: "非法地址格式"},
	}

	out, err := FormatImportDiagnosticsCSV(diags)
	if err != nil {
		t.Fatalf("FormatImportDiagnosticsCSV failed: %v", err)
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
	if records[1][0] != "3" || records[1][3] != ImportSeverityWarning || records[2][0] != "7" || records[2][3] != ImportSeverityError {
		t.Fatalf("unexpected csv rows: %+v", records)
	}
}
