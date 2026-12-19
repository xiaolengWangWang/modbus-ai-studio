package web

import (
	"context"
	"strings"
	"testing"
	"time"

	"modbus-ai-studio/internal/diag"
	"modbus-ai-studio/internal/modbus"
	"modbus-ai-studio/internal/workbench"
)

func TestFieldCacheSessionAndBits(t *testing.T) {
	a, b := 0, 1
	tbl, err := newTable(TableConfig{Slave: 1, Function: 3, Address: "0", Count: 1,
		Points: []PointConfig{{Name: "开关", Type: "BOOL", Bit: &a}, {Name: "开关", Type: "BOOL", Bit: &b}}})
	if err != nil {
		t.Fatal(err)
	}
	owner := context.Background()
	at := time.Now()
	put := func(word uint16, when time.Time) {
		tbl.cache.record(owner, &modbus.Response{Registers: []uint16{word}}, when, "")
	}
	put(0, at)
	put(2, at.Add(time.Second))
	got := tbl.cachedSamples(owner, true)
	if !got[0].Unchanged || got[1].Unchanged || got[1].Point.NumericValue != 1 {
		t.Fatal(got)
	}
	if got := tbl.cachedSamples(context.TODO(), true); !got[0].LastOK.IsZero() || got[0].Point.HasNumeric {
		t.Fatal("old session leaked", got)
	}
	tbl.cache.record(owner, nil, at.Add(2*time.Second), "超时")
	if got := tbl.cachedSamples(owner, true); got[0].Point.Quality != "超时" || got[0].Unchanged {
		t.Fatal(got)
	}
	put(2, at.Add(3*time.Second))
	if tbl.cachedSamples(owner, true)[0].Unchanged {
		t.Fatal("comparison across error")
	}
	for _, fc := range []int{1, 2} {
		tbl, err = newTable(TableConfig{Slave: 1, Function: fc, Address: "0", Count: 2})
		if err != nil {
			t.Fatal(err)
		}
		tbl.cache.record(owner, &modbus.Response{Bits: []bool{false, true}}, at, "")
		got = tbl.cachedSamples(owner, true)
		if len(got) != 2 || !got[0].Point.HasNumeric || got[1].Point.NumericValue != 1 {
			t.Fatal(got)
		}
	}
}

func TestReadOnlyFieldAPI(t *testing.T) {
	e := newEnv(t)
	for path, method := range map[string]string{"/api/health": "GET", "/api/checklist": "POST", "/api/export": "POST"} {
		if code := e.call(method, path, nil, nil); code != 401 {
			t.Fatal(path, code)
		}
	}
	e.login()
	if e.call("GET", "/api/health", nil, nil) != 409 {
		t.Fatal("expected disconnected status")
	}
	if e.call("POST", "/api/connect", ConnConfig{Mode: "tcp", Simulator: true}, nil) != 200 {
		t.Fatal("simulator failed")
	}
	if e.call("POST", "/api/tables", TableConfig{Slave: 1, Function: 3, Address: "0", Count: 2, IntervalMs: 60000}, nil) != 200 {
		t.Fatal("add table failed")
	}
	e.wait("读取", func(v stateView) bool { return len(v.Tables) == 1 && v.Tables[0].Status == "ok" })
	before := e.srv.packets.last()
	var h struct{ Report diag.LinkHealthReport }
	if e.call("GET", "/api/health", nil, &h) != 200 || len(h.Report.Profiles) != 1 || h.Report.Profiles[0].Success != 1 {
		t.Fatal(h)
	}
	var result struct {
		Snapshot string
		Report diag.ChecklistReport
		Files  map[string]string
	}
	if e.call("POST", "/api/checklist", nil, &result) != 200 || !result.Report.Valid() || result.Report.Passed != 2 {
		t.Fatal(result.Report)
	}
	if s, err := workbench.Parse(result.Snapshot); err != nil || len(s.Items) != 2 {
		t.Fatal("offline snapshot", err, len(s.Items))
	}
	for _, ext := range []string{"md", "csv", "html"} {
		if !strings.Contains(result.Files[ext], result.Report.PayloadSHA256) {
			t.Fatal("inconsistent export", ext)
		}
	}
	var out struct {
		MappingCSV string
		Content string
		Blocked bool
	}
	if e.call("POST", "/api/export", map[string]any{"target": "telegraf"}, &out) != 200 || !out.Blocked || out.Content != "" {
		t.Fatal("silent fallback", out)
	}
	if e.call("POST", "/api/export", map[string]any{"target": "viscada"}, &out) != 200 || out.Blocked || !strings.HasPrefix(out.Content, "\uFEFF") {
		t.Fatal(out)
	}
	if !strings.Contains(out.MappingCSV, "40001") {
		t.Fatal(out.MappingCSV)
	}
	if before != e.srv.packets.last() {
		t.Fatal("diagnostics sent extra frames")
	}
}
