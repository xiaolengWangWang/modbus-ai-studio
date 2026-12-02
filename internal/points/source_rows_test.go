package points

import (
	"context"
	"slices"
	"strings"
	"testing"
)

func TestImportReportsPhysicalRows(t *testing.T) {
	data := []byte("地址,名称,类型\n\n40001,\"两行\n名称\",UINT16\n40002,另一点,UINT16\n")
	imp, err := ParseFile("points.csv", data)
	if err != nil || !slices.Equal(imp.SourceRows, []int{3, 5}) {
		t.Fatalf("source rows = %v, err = %v", imp.SourceRows, err)
	}
	bad := strings.Replace(string(data), "40002", "40001", 1)
	if _, err := ParseFile("points.csv", []byte(bad)); err == nil || !strings.Contains(err.Error(), "第 5 行") {
		t.Fatalf("duplicate must identify its physical row, got %v", err)
	}
	var rows []int
	sheet := []byte(`<worksheet><sheetData><row r="7"><c><v>1</v></c></row><row r="19"><c><v>2</v></c></row></sheetData></worksheet>`)
	if _, err := parseSheet(context.Background(), sheet, nil, false, nil, &rows); err != nil || !slices.Equal(rows, []int{7, 19}) {
		t.Fatalf("spreadsheet source rows = %v, err = %v", rows, err)
	}
}
