package aidebug

import (
	"context"
	"encoding/json"
	"modbus-ai-studio/internal/ai"
	"modbus-ai-studio/internal/modbus"
	"modbus-ai-studio/internal/points"
	"strings"
	"testing"
)

type demo struct {
	values   []uint16
	requests int
}

func (d *demo) Mode() modbus.Mode { return modbus.ModeTCP }
func (d *demo) Do(_ context.Context, r modbus.Request) (*modbus.Response, error) {
	d.requests++
	if r.Slave != 1 {
		return nil, modbus.ErrTimeout
	}
	if int(r.Address)+int(r.Quantity) > len(d.values) {
		return nil, &modbus.ExceptionError{Function: r.Function, Code: modbus.ExceptionIllegalDataAddress}
	}
	return &modbus.Response{Registers: d.values[int(r.Address) : int(r.Address)+int(r.Quantity)]}, nil
}
func TestDiscoveryAndVerifiedTarget(t *testing.T) {
	dev := &demo{values: []uint16{653, 0, 653}}
	tools := New(Scope{From: 1, To: 2, Start: 0, End: 3, Function: 3, Values: true}, dev)
	run := func(call ai.ToolCall) string {
		t.Helper()
		v, err := tools.Run(context.Background(), call)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(v)
		return string(b)
	}
	off := 0
	if x := run(ai.ToolCall{Tool: "stations", Offset: &off, Count: 1}); !strings.Contains(x, "no_response") {
		t.Fatal(x)
	}
	for _, name := range []string{"search", "probe", "verify"} {
		x := run(ai.ToolCall{Tool: name, Slave: 1, Offset: &off, Count: 4})
		if !strings.Contains(x, "02") {
			t.Fatal(x)
		}
	}
	target := 65.3
	q := ai.ToolCall{Tool: "find", Slave: 1, Target: &target, Tolerance: 0.01}
	run(q)
	if !strings.Contains(tools.Report(), "多个地址吻合") {
		t.Fatal(tools.Report())
	}
	dev.values[2] = 29
	x := run(q)
	if !strings.Contains(x, "40001") || strings.Contains(x, "40003") {
		t.Fatal(x)
	}
	dev.values[0] = 13
	if x := run(q); strings.Contains(x, "40001") {
		t.Fatal("stale snapshot misreported")
	}
}
func TestScopeAndPrivacy(t *testing.T) {
	dev := &demo{values: []uint16{54321}}
	tools := New(Scope{From: 1, To: 1, Start: 0, End: 0, Function: 3}, dev)
	off := 0
	for _, call := range []ai.ToolCall{{Tool: "read", Slave: 2, Offset: &off, Count: 1}, {Tool: "compare", Slave: 1, Offset: &off, Count: 1}, {Tool: "search", Slave: 1, Offset: &off, Count: 2}, {Tool: "apply"}} {
		if _, err := tools.Run(context.Background(), call); err == nil {
			t.Fatal("unexpected action")
		}
	}
	if dev.requests != 0 {
		t.Fatal("sent unauthorized request")
	}
	v, err := tools.Run(context.Background(), ai.ToolCall{Tool: "read", Slave: 1, Offset: &off, Count: 1})
	b, _ := json.Marshal(v)
	if err != nil || strings.Contains(string(b), "54321") {
		t.Fatal(string(b), err)
	}
}

type delayedDemo struct{ demo }

func (d *delayedDemo) Do(ctx context.Context, r modbus.Request) (*modbus.Response, error) {
	if d.requests == 2 {
		d.values[1] = 653
	}
	return d.demo.Do(ctx, r)
}
func TestWatchDelayedAndVerify(t *testing.T) {
	d := &delayedDemo{demo{values: []uint16{3, 21}}}
	tools := New(Scope{From: 1, To: 1, Function: 3, End: 1, Values: true}, d)
	off := 0
	call := ai.ToolCall{Tool: "watch", Slave: 1, Offset: &off, Count: 2}
	v, err := tools.Run(context.Background(), call)
	if err != nil || d.requests != 5 {
		t.Fatal(v, err)
	}
	samples := v.(map[string]any)["samples"].([]map[string]any)
	if len(samples[1]["changed_offsets"].([]uint16)) != 0 || samples[2]["changed_offsets"].([]uint16)[0] != 1 {
		t.Fatal(samples)
	}
	v, err = tools.Run(context.Background(), ai.ToolCall{Tool: "changes", Slave: 1})
	b, _ := json.Marshal(v)
	if err != nil || !strings.Contains(string(b), `"before":21`) {
		t.Fatal(string(b), err)
	}
	target := 65.3
	_, err = tools.Run(context.Background(), ai.ToolCall{Tool: "find", Slave: 1, Target: &target, Tolerance: 0.01})
	if err != nil || !strings.Contains(tools.Report(), "40002") || d.requests < 6 {
		t.Fatal(tools.Report(), err)
	}
}
func TestWatchPrivateAndOffline(t *testing.T) {
	d := &demo{values: []uint16{54321}}
	tools := New(Scope{From: 1, To: 2, Function: 3, End: 0}, d)
	off := 0
	call := ai.ToolCall{Tool: "watch", Slave: 1, Offset: &off, Count: 1}
	v, err := tools.Run(context.Background(), call)
	b, _ := json.Marshal(v)
	if err != nil || strings.Contains(string(b), "54321") || strings.Contains(string(b), "words") || len(tools.points)+len(tools.reads) != 0 {
		t.Fatal(string(b), err)
	}
	call.Slave = 2
	v, err = tools.Run(context.Background(), call)
	if err != nil || d.requests != 8 || v.(map[string]any)["incomplete"] != true {
		t.Fatal(v, err)
	}
}

type gapDevice struct {
	demo
	calls     int
	transient bool
}

func (d *gapDevice) Do(ctx context.Context, r modbus.Request) (*modbus.Response, error) {
	if r.Address <= 57 && int(r.Address)+int(r.Quantity) > 57 {
		if r.Quantity == 1 {
			d.calls++
		}
		if !d.transient || d.calls < 2 {
			return nil, &modbus.ExceptionError{Function: r.Function, Code: modbus.ExceptionIllegalDataAddress}
		}
	}
	return d.demo.Do(ctx, r)
}
func TestLocateGap(t *testing.T) {
	for _, transient := range []bool{false, true} {
		dev := &gapDevice{demo: demo{values: make([]uint16, 125)}, transient: transient}
		tools := New(Scope{From: 1, To: 1, Function: 3, End: 124}, dev)
		off := 0
		v, err := tools.Run(context.Background(), ai.ToolCall{Tool: "locate", Slave: 1, Offset: &off, Count: 125})
		if err != nil || dev.calls != 2 || tools.requests > 16 {
			t.Fatal(v, err, dev.calls, tools.requests)
		}
		confirmed := v.(map[string]any)["repeated_single_02"].([]string)
		if transient && len(confirmed) != 0 || !transient && (len(confirmed) != 1 || !strings.Contains(confirmed[0], "40058")) {
			t.Fatal(v)
		}
	}
}
func TestLocateTimeout(t *testing.T) {
	d := &demo{}
	tools := New(Scope{From: 2, To: 2, Function: 3, End: 124}, d)
	off := 0
	v, err := tools.Run(context.Background(), ai.ToolCall{Tool: "locate", Slave: 2, Offset: &off, Count: 125})
	if err != nil || d.requests != 1 || v.(map[string]any)["incomplete"] != true {
		t.Fatal(v, err)
	}
}
func TestLocalPointCheck(t *testing.T) {
	dev := &demo{values: []uint16{653}}
	tools := New(Scope{From: 1, To: 1, Function: 3, End: 0, Values: true}, dev)
	lo, hi := 0.0, 60.0
	tools.UseTable([]points.Point{{Name: "private-name", Type: modbus.TypeUint16, Area: modbus.AreaHoldingRegisters, Scale: 0.1, Min: &lo, Max: &hi}})
	off := 0
	v, err := tools.Run(context.Background(), ai.ToolCall{Tool: "read", Offset: &off, Slave: 1, Count: 1})
	b, _ := json.Marshal(v)
	if err != nil || strings.Contains(string(b), "private-name") || !strings.Contains(string(b), "40001 超出") {
		t.Fatal(string(b), err)
	}
}

func TestZeroPaddingAmbiguity(t *testing.T) {
	d := &demo{values: make([]uint16, 32)}
	d.values[13] = 653
	tools := New(Scope{From: 1, To: 1, Function: 3, End: 31, Values: true}, d)
	off := 0
	target := 65.3
	_, err := tools.Run(context.Background(), ai.ToolCall{Tool: "search", Slave: 1, Offset: &off, Count: 32})
	if err != nil {
		t.Fatal(err)
	}
	v, err := tools.Run(context.Background(), ai.ToolCall{Tool: "find", Slave: 1, Target: &target, Tolerance: .01})
	if err != nil || v.(map[string]any)["distinct_addresses"].(int) < 2 || !strings.Contains(tools.Report(), "多个地址吻合") {
		t.Fatal(v, err)
	}
}
