package points

import (
	"bytes"
	"encoding/csv"
	"strings"
	"testing"
)

func TestToPointDraftsFilteringAndAddressFormatting(t *testing.T) {
	samples := []ProbeRegisterSample{
		{SlaveID: 1, FunctionCode: 3, Offset: 10, Readable: true, RawValue: 0, HasValue: true},
		{SlaveID: 1, FunctionCode: 3, Offset: 0, Readable: true, RawValue: 235, HasValue: true},
		{SlaveID: 1, FunctionCode: 3, Offset: 5, Readable: false, RawValue: 99, HasValue: true},
		{SlaveID: 1, FunctionCode: 4, Offset: 2, Readable: true, RawValue: 120, HasValue: true},
		{SlaveID: 1, FunctionCode: 1, Offset: 0, Readable: true, RawValue: 1, HasValue: true},
	}

	// All readable with manual addresses
	all := ToPointDrafts(samples, ProbeToDraftOptions{UseManualAddress: true})
	if len(all) != 4 {
		t.Fatalf("expected 4 readable drafts, got %d (%+v)", len(all), all)
	}
	// Sorted by (SlaveID, FunctionCode, Offset): FC01@0, FC03@0, FC03@10, FC04@2
	if all[0].Address != "00001" || all[0].DataType != "BOOL" || all[0].Region != "coil" {
		t.Fatalf("unexpected FC01 draft: %+v", all[0])
	}
	if all[1].Address != "40001" || all[1].DataType != "UINT16" || all[1].Access != "RW" {
		t.Fatalf("unexpected FC03@0 draft: %+v", all[1])
	}
	if all[3].Address != "30003" || all[3].Access != "RO" || all[3].Region != "input" {
		t.Fatalf("unexpected FC04@2 draft: %+v", all[3])
	}

	// Only non-zero + offset range [0, 5] + custom prefix
	nonZero := ToPointDrafts(samples, ProbeToDraftOptions{
		OnlyNonZero:    true,
		UseRangeFilter: true,
		MinOffset:      0,
		MaxOffset:      5,
		NamePrefix:     "Station1",
	})
	if len(nonZero) != 3 {
		t.Fatalf("expected 3 non-zero drafts in [0,5], got %d (%+v)", len(nonZero), nonZero)
	}
	if nonZero[1].Name != "Station1_0000" || nonZero[1].Address != "0" {
		t.Fatalf("unexpected custom prefix/offset draft: %+v", nonZero[1])
	}
}

func TestFormatStandardTemplateCSVExamplesAndRoundTrip(t *testing.T) {
	// Empty drafts -> built-in examples
	tplBytes, err := FormatStandardTemplateCSV(nil)
	if err != nil {
		t.Fatalf("FormatStandardTemplateCSV(nil) failed: %v", err)
	}
	if !bytes.HasPrefix(tplBytes, []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatal("expected UTF-8 BOM prefix on standard template CSV")
	}

	decoded, err := DecodeCSVBytes(tplBytes, CSVDecodeOptions{})
	if err != nil {
		t.Fatalf("DecodeCSVBytes on template failed: %v", err)
	}
	if !decoded.HasBOM || decoded.Encoding != "utf-8" || decoded.Separator != ',' {
		t.Fatalf("unexpected decoded template metadata: %+v", decoded)
	}

	r := csv.NewReader(strings.NewReader(decoded.Text))
	rows, err := r.ReadAll()
	if err != nil {
		t.Fatalf("parse template CSV failed: %v", err)
	}
	if len(rows) != 4 {
		t.Fatalf("expected header + 3 example rows, got %d", len(rows))
	}

	// Verify exported headers pass P1 ResolveHeaderColumns with zero missing required slots
	mapping := ResolveHeaderColumns(rows[0], nil)
	if len(mapping.MissingRequired) != 0 {
		t.Fatalf("standard template headers missing required slots: %v", mapping.MissingRequired)
	}
	if mapping.ColumnIndex[SlotName] != 0 || mapping.ColumnIndex[SlotAddress] != 3 || mapping.ColumnIndex[SlotType] != 4 {
		t.Fatalf("unexpected header slot indices: %+v", mapping.ColumnIndex)
	}
}

func TestFormatStandardTemplateCSVFromProbeDrafts(t *testing.T) {
	drafts := ToPointDrafts([]ProbeRegisterSample{
		{SlaveID: 2, FunctionCode: 3, Offset: 100, Readable: true, RawValue: 42, HasValue: true},
	}, ProbeToDraftOptions{UseManualAddress: true})

	out, err := FormatStandardTemplateCSV(drafts)
	if err != nil {
		t.Fatalf("FormatStandardTemplateCSV(drafts) failed: %v", err)
	}

	r := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(out, []byte{0xEF, 0xBB, 0xBF})))
	rows, err := r.ReadAll()
	if err != nil {
		t.Fatalf("parse probe template CSV failed: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("expected header + 1 draft row, got %d", len(rows))
	}
	if rows[1][0] != "HR_0100" || rows[1][1] != "2" || rows[1][3] != "40101" || !strings.Contains(rows[1][9], "自动生成") {
		t.Fatalf("unexpected probe draft CSV row: %+v", rows[1])
	}
}
