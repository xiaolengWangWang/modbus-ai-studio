package workbench

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"modbus-ai-studio/internal/diag"
)

const legacy = `{"At":"2026-12-19T00:00:00Z","Version":1,"Source":"test","Samples":[{"Window":"get","Point":{"Key":{"SlaveID":1,"Area":"4x","Offset":0,"Name":"40001 温度"},"ScaledText":"1","HasNumeric":true,"NumericValue":1}}],"future":42}`

func TestProjectRoundTrip(t *testing.T) {
	next := strings.NewReplacer("40001 温度", "温度", "4x", "holding", `"ScaledText":"1"`, `"ScaledText":"2"`, `"NumericValue":1`, `"NumericValue":2`).Replace(legacy)
	p := Project{Name: "工位", Left: "\uFEFF" + legacy + "\r\n", Right: next}
	rows, err := p.Compare(false)
	if err != nil || len(rows) != 1 || rows[0].DeltaText != "+1" {
		t.Fatal(rows, err)
	}
	d := Device{Gateway: "线体", Slave: 1, Alias: "泵"}
	if err := p.Upsert(d, false); err != nil {
		t.Fatal(err)
	}
	const hits = `{"found":[{"slave":1,"note":"ok"},{"slave":2,"probe":"30001"}]}`
	for _, g := range []string{"线体", "线体", "二号"} {
		if err := p.ImportScan(g, hits); err != nil {
			t.Fatal(err)
		}
	}
	b, err := p.Encode()
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := Open(string(b))
	if err != nil || loaded.Left != p.Left || loaded.Right != next || len(loaded.Devices) != 4 {
		t.Fatal(loaded, err)
	}
	if err := loaded.ImportScan("线体", `{"found":[{"slave":1,"note":"bad"},{"slave":0}]}`); err == nil {
		t.Fatal("invalid scan accepted")
	}
	ok := false
	for _, x := range loaded.Devices {
		if x.Gateway == d.Gateway && x.Slave == 1 && x.Alias == "泵" && x.Evidence == "ok" {
			ok = true
		}
	}
	if !ok {
		t.Fatal("lost metadata or partially applied bad scan")
	}
	loaded.Left += " "
	b, _ = json.Marshal(loaded)
	if _, err := Open(string(b)); err == nil {
		t.Fatal("missing digest check")
	}
}

func TestTCPUnitZero(t *testing.T) {
	raw := strings.Replace(legacy, `"SlaveID":1`, `"SlaveID":0`, 1)
	s, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	k := diag.PointKey{Area: "4x", Name: "温度"}
	if item, ok := s.Items[k]; !ok || item.ScaledText != "1" || item.Key != k {
		t.Fatal(s)
	}
	for _, field := range []string{`"SlaveID":0,`, `"Offset":0,`} {
		if _, err := Parse(strings.Replace(raw, field, "", 1)); err == nil {
			t.Fatal("missing field", field)
		}
	}
}

func TestSnapshotBoundaries(t *testing.T) {
	for _, bad := range []string{"{}", "[]", legacy + legacy, strings.Replace(legacy, "4x", "bad", 1)} {
		if _, err := Parse(bad); err == nil {
			t.Fatal(bad)
		}
	}
	if _, err := Read(strings.NewReader("abc"), 2); err == nil {
		t.Fatal("oversize")
	}
	var s Snapshot
	if err := json.Unmarshal([]byte(legacy), &s); err != nil {
		t.Fatal(err)
	}
	s.Samples = append(s.Samples, s.Samples[0])
	b, _ := json.Marshal(s)
	if _, err := Parse(string(b)); err == nil {
		t.Fatal("duplicate key")
	}
	max := strings.Replace(legacy, `"ScaledText":"1"`, `"ScaledText":"18446744073709551615"`, 1)
	p := Project{Left: strings.Replace(max, "615", "614", 1), Right: max}
	rows, err := p.Compare(false)
	if err != nil || len(rows) != 1 || rows[0].DeltaText != "+1" {
		t.Fatal(rows, err)
	}
}

func BenchmarkProject10k(b *testing.B) {
	var p Project
	for n := range 2 {
		samples := make([]diag.ChecklistSample, 10000)
		for i := range samples {
			samples[i].Point = diag.SnapshotItem{
				Key: diag.PointKey{SlaveID: 1, Area: "4x", Offset: uint16(i), Name: fmt.Sprintf("T%d", i)},
				ScaledText: fmt.Sprint(i+n), NumericValue: float64(i+n), HasNumeric: true,
			}
		}
		data, err := json.Marshal(Capture("bench", samples))
		if err != nil {
			b.Fatal(err)
		}
		p.Left, p.Right = p.Right, string(data)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		rows, err := p.Compare(false)
		if err != nil || len(rows) != 10000 {
			b.Fatal(len(rows), err)
		}
	}
}
