package diag

import (
	"encoding/csv"
	"math"
	"strings"
	"testing"
	"time"
)

func TestChecklistRules(t *testing.T) {
	now := time.Unix(100, 0)
	good := ChecklistSample{LastOK: now, Point: SnapshotItem{Quality: "ok", HasNumeric: true, NumericValue: 1, ScaledText: "1"}}
	if r := EvaluateChecklist(now, "", nil, ChecklistOptions{}); r.Status != "无样本" {
		t.Fatal(r)
	}
	for _, tc := range []struct {
		name   string
		change func(*ChecklistSample)
		want   string
	}{
		{"good", func(*ChecklistSample) {}, "通过"},
		{"timeout", func(s *ChecklistSample) { s.Point.Quality = "timeout" }, "失败"},
		{"empty", func(s *ChecklistSample) { s.Point = SnapshotItem{} }, "失败"},
		{"no timestamp", func(s *ChecklistSample) { s.LastOK = time.Time{} }, "失败"},
		{"stale", func(s *ChecklistSample) { s.LastOK = now.Add(-11 * time.Second) }, "失败"},
		{"slow poll", func(s *ChecklistSample) { s.Scan = 5 * time.Second; s.LastOK = now.Add(-14 * time.Second) }, "通过"},
		{"nan", func(s *ChecklistSample) { s.Point.NumericValue = math.NaN() }, "失败"},
		{"inf", func(s *ChecklistSample) { s.Point.NumericValue = math.Inf(1) }, "失败"},
		{"limits", func(s *ChecklistSample) { s.HasLimits = true; s.Low = 2; s.High = 5 }, "预警"},
		{"enum", func(s *ChecklistSample) { s.Enum = map[int]string{0: "关"} }, "预警"},
		{"fractional enum", func(s *ChecklistSample) { s.Point.NumericValue = 1.5; s.Enum = map[int]string{1: "开"} }, "预警"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := good
			tc.change(&s)
			r := EvaluateChecklist(now, "", []ChecklistSample{s}, ChecklistOptions{})
			if r.Status != tc.want || r.Rows[0].Status != tc.want || !r.Valid() || r.Failed+r.Passed+r.Review != 1 {
				t.Fatal(r)
			}
			if r.Failed > 0 && r.Rows[0].Value != "" {
				t.Fatal("cached value leaked")
			}
		})
	}
	good.Point.NumericValue = 0
	good.Unchanged = true
	good.Point.ScaledText = "0"
	if EvaluateChecklist(now, "", []ChecklistSample{good}, ChecklistOptions{}).Passed != 1 {
		t.Fatal("opt-in warnings enabled by default")
	}
	r := EvaluateChecklist(now, "", []ChecklistSample{good}, ChecklistOptions{true, true})
	if r.Review != 1 || !strings.Contains(r.Rows[0].Reason, "零值") || !strings.Contains(r.Rows[0].Reason, "死值") {
		t.Fatal(r)
	}
}

func TestChecklistExports(t *testing.T) {
	now := time.Unix(100, 0)
	samples := []ChecklistSample{{LastOK: now, Point: SnapshotItem{Key: PointKey{Name: "=1+2"}, ScaledText: "<script>\n![x](http://invalid)"}}}
	r := EvaluateChecklist(now, "全部", samples, ChecklistOptions{})
	other := EvaluateChecklist(now, "全部", samples, ChecklistOptions{})
	if !r.Valid() || len(r.PayloadSHA256) != 64 || r.PayloadSHA256 != other.PayloadSHA256 {
		t.Fatal(r)
	}
	for _, text := range []string{r.HTML(), r.Markdown(), string(r.CSV())} {
		if !strings.Contains(text, r.PayloadSHA256) {
			t.Fatal(text)
		}
	}
	if strings.Contains(r.HTML(), "<script>") || strings.Contains(r.Markdown(), "\n![x]") {
		t.Fatal("active markup")
	}
	data := string(r.CSV())
	if !strings.HasPrefix(data, "\uFEFF") {
		t.Fatal("missing BOM")
	}
	rows, err := csv.NewReader(strings.NewReader(strings.TrimPrefix(data, "\uFEFF"))).ReadAll()
	if err != nil || len(rows) != 2 || rows[1][6] != "'=1+2" {
		t.Fatal(rows, err)
	}
	r.Rows[0].Value = "modified"
	if r.Valid() {
		t.Fatal("modified payload accepted")
	}
}
