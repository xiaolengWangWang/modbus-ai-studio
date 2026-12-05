package trend

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"io"
	"strings"
	"testing"
	"time"
)

func TestBoundedTrendAndArchive(t *testing.T) {
	b := New("device", []Series{{Label:"=point", Unit:"℃"}, {Label:"B", Unit:"℃"}})
	start := time.Unix(100,0)
	for i := 0; i < MaxSamples+1; i++ {
		b.Add(start.Add(time.Duration(i)*time.Second), []string{"9007199254740993", "NaN"})
	}
	d := b.Snapshot()
	if len(d.Samples) != MaxSamples || !d.Samples[0].Time.Equal(start.Add(time.Second)) || d.Samples[0].Values[1] != "" {
		t.Fatalf("bad bounded history: %d", len(d.Samples))
	}
	d.Samples[0].Values[0] = "0"
	if b.Snapshot().Samples[0].Values[0] != "9007199254740993" {
		t.Fatal("snapshot aliases captured data")
	}
	d = b.Snapshot().Between(start.Add(2*time.Second), start.Add(3*time.Second))
	if len(d.Samples) != 2 { t.Fatal("incorrect time filter") }
	raw, err := d.Export("json")
	if err != nil { t.Fatal(err) }
	got, err := Decode(raw)
	if err != nil || len(got.Samples) != 2 || got.Samples[0].Values[0] != "9007199254740993" { t.Fatalf("archive: %v %+v", err, got) }
	csv, err := d.Export("csv")
	if err != nil || !strings.Contains(string(csv), "'=point") || !strings.Contains(string(csv), "9007199254740993") { t.Fatalf("csv: %v %s", err, csv) }
	xlsx, err := d.Export("xlsx")
	if err != nil { t.Fatal(err) }
	z, err := zip.NewReader(bytes.NewReader(xlsx), int64(len(xlsx)))
	if err != nil { t.Fatal(err) }
	if len(z.File) != 5 { t.Fatalf("wrong workbook parts: %d", len(z.File)) }
	for _, file := range z.File {
		rc, err := file.Open()
		if err != nil { t.Fatal(err) }
		data, err := io.ReadAll(rc)
		rc.Close()
		if err != nil { t.Fatal(err) }
		dec := xml.NewDecoder(bytes.NewReader(data))
		for {
			_, err = dec.Token()
			if err == io.EOF { break }
			if err != nil { t.Fatalf("%s: %v", file.Name, err) }
		}
		if file.Name == "xl/worksheets/sheet1.xml" && !strings.Contains(string(data), `r="B2" t="inlineStr"`) {
			t.Fatal("large integer must be text in Excel")
		}
	}
}

func TestTrendRejectsInvalidArchive(t *testing.T) {
	for _, input := range []string{
		`{"version":2,"series":[{"label":"x"}]}`,
		`{"version":1,"series":[{"label":"x","unit":"A"},{"label":"y","unit":"V"}]}`,
		`{"version":1,"series":[{"label":"x"}],"samples":[{"time":"2026-01-01T00:00:00Z","values":["Inf"]}]}`,
	} {
		if _, err := Decode([]byte(input)); err == nil { t.Fatalf("accepted %s", input) }
	}
}
