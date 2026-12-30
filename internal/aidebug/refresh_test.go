package aidebug

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"modbus-ai-studio/internal/ai"
	"modbus-ai-studio/internal/modbus"
	"modbus-ai-studio/internal/regsearch"
)

type transientDevice struct{ n int }

func (d *transientDevice) Mode() modbus.Mode { return modbus.ModeTCP }
func (d *transientDevice) Do(context.Context, modbus.Request) (*modbus.Response, error) {
	d.n++
	samples := [...]uint16{0, 0, 1, 0, 0}
	return &modbus.Response{Registers: []uint16{samples[d.n-1]}}, nil
}

func TestWatchRetainsTransientChanges(t *testing.T) {
	d := new(transientDevice)
	ctx := context.Background()
	off := 0
	a := New(Scope{From: 1, To: 1, Function: 3, Start: 0, End: 0, Values: true}, d)
	for _, q := range []ai.ToolCall{{Tool: "watch", Slave: 1, Offset: &off, Count: 1, WaitMS: 100}, {Tool: "changes", Slave: 1}} {
		v, e := a.Run(ctx, q)
		if e != nil {
			t.Fatal(e)
		}
		b, _ := json.Marshal(v)
		if q.Tool == "changes" && (!strings.Contains(string(b), `"bit_mask":1`) || !strings.Contains(string(b), `"net_changed":false`) || !strings.Contains(a.Report(), "已恢复初值")) {
			t.Error("pulse omitted from changes")
		}
	}
}

func TestFindRefreshesNewCandidates(t *testing.T) {
	d := &demo{values: []uint16{132, 653, 441, 332, 232}}
	off := 0
	ctx := context.Background()
	a := New(Scope{From: 1, To: 1, Function: 3, Start: 0, End: 4, Values: true}, d)
	_, e := a.Run(ctx, ai.ToolCall{Tool: "search", Slave: 1, Offset: &off, Count: 5})
	if e != nil {
		t.Fatal(e)
	}
	d.values[3] = 653
	target := 65.3
	v, e := a.Run(ctx, ai.ToolCall{Tool: "find", Slave: 1, Target: &target, Tolerance: 0.01})
	if e != nil {
		t.Fatal(e)
	}
	b, _ := json.Marshal(v)
	if !strings.Contains(string(b), `"distinct_addresses":2`) || !strings.Contains(string(b), "40004") || !strings.Contains(string(b), "40002") {
		t.Fatal(string(b))
	}
}

func TestFindRefreshBudgetAndGaps(t *testing.T) {
	for _, remaining := range []int{0, 1, 2, 8} {
		d := &demo{values: []uint16{653, 0, 653}}
		a := New(Scope{From: 1, To: 1, Function: 3, End: 2, Values: true}, d)
		a.requests = RequestLimit - remaining
		for _, off := range []uint16{0, 2} {
			a.AddPoints([]regsearch.RegisterEntry{{Status: "ok", Slave: 1, Offset: off, Area: modbus.AreaHoldingRegisters, Raw: 653}})
		}
		target := 65.3
		v, err := a.Run(context.Background(), ai.ToolCall{Tool: "find", Slave: 1, Target: &target, Tolerance: .01})
		if err != nil {
			t.Fatal(err)
		}
		m := v.(map[string]any)
		if d.requests > remaining || m["requests"] != d.requests || m["partial"] != (remaining < 4) || m["refreshed"] != min(2, remaining/2) {
			t.Fatal(remaining, m)
		}
		if remaining == 8 && d.requests != 4 {
			t.Fatal("gap crossed", d.requests)
		}
	}
}
