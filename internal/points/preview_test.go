package points

import (
	"context"
	"golang.org/x/text/encoding/simplifiedchinese"
	"testing"
)

func TestCSVPreviewAliasesAndRows(t *testing.T) {
	raw, err := simplifiedchinese.GB18030.NewEncoder().Bytes([]byte("Address;点名;DataType;Scale;Unit\n\n40001;温度;INT16;0.1;℃\n"))
	if err != nil {
		t.Fatal(err)
	}
	imp, meta, err := ParseCSVPreview(context.Background(), raw, CSVDecodeOptions{}, nil)
	if err != nil || meta.Encoding != "gb18030" || meta.Separator != ';' || len(imp.Points) != 1 || imp.Points[0].Name != "温度" || imp.Points[0].Scale != 0.1 || imp.SourceRows[0] != 3 {
		t.Fatalf("%+v %+v %v", imp, meta, err)
	}
	if _, _, err := ParseCSVPreview(context.Background(), raw, CSVDecodeOptions{Separator: ','}, nil); err == nil {
		t.Fatal("incorrect override accepted")
	}
}
func TestCSVPreviewRejectsAmbiguityAndOverlap(t *testing.T) {
	for _, s := range []string{"地址,名称,点名,类型\n40001,A,B,INT16", "offset,name,type\n40001,A,INT16", "地址,名称,类型\n40001,A,FLOAT32\n40002,B,INT16"} {
		if _, _, err := ParseCSVPreview(context.Background(), []byte(s), CSVDecodeOptions{}, nil); err == nil {
			t.Fatal(s)
		}
	}
}

func TestCSVPreviewTemplateAndStations(t *testing.T) {
	data, err := FormatStandardTemplateCSV(nil)
	if err != nil {
		t.Fatal(err)
	}
	imp, _, err := ParseCSVPreview(context.Background(), data, CSVDecodeOptions{}, nil)
	if err != nil || len(imp.Points) != 3 || len(imp.Notes) == 0 {
		t.Fatalf("template %+v %v", imp, err)
	}
	if _, _, err := ParseCSVPreview(context.Background(), []byte("从站ID,地址,名称,类型\n1,40001,A,INT16\n2,40002,B,INT16"), CSVDecodeOptions{}, nil); err == nil {
		t.Fatal("multiple slaves merged")
	}
}
