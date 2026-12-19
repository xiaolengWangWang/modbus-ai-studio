package modbus

import (
	"context"
	"errors"
	"slices"
	"testing"
)

func TestSmartPlanReads(t *testing.T) {
	var plan SmartPlan
	var calls []uint16
	req := Request{Function: FuncReadHoldingRegisters, Slave: 1, Address: 10, Quantity: 4}
	cut := SplitBoundary(4, func(i int) bool { return i != 2 })
	if cut != 1 || SplitBoundary(2, func(int) bool { return false }) != 0 {
		t.Fatal(cut)
	}
	do := func(_ context.Context, r Request) (*Response, error) {
		calls = append(calls, r.Quantity)
		if r.Quantity == 4 {
			return nil, &ExceptionError{Function: r.Function, Code: ExceptionIllegalDataAddress}
		}
		v := make([]uint16, r.Quantity)
		for i := range v {
			v[i] = r.Address + uint16(i)
		}
		return &Response{Function: r.Function, Registers: v}, nil
	}
	for range 2 {
		r, err := plan.Read(t.Context(), req, cut, do)
		if err != nil || !slices.Equal(r.Registers, []uint16{10, 11, 12, 13}) {
			t.Fatal(r, err)
		}
	}
	if !slices.Equal(calls, []uint16{4, 1, 3, 1, 3}) {
		t.Fatal(calls)
	}
	calls = nil
	_, err := plan.Read(t.Context(), req, 0, do)
	if err == nil || len(calls) != 1 {
		t.Fatal("disabled", calls)
	}
	for _, fn := range []FunctionCode{FuncWriteMultipleRegisters, FuncReadCoils} {
		req.Function = fn
		calls = nil
		_, _ = plan.Read(t.Context(), req, 1, do)
		if len(calls) != 1 {
			t.Fatal(fn)
		}
	}
	req.Function = FuncReadInputRegisters
	calls = nil
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r, err := plan.Read(ctx, req, cut, func(ctx context.Context, part Request) (*Response, error) {
		if part.Quantity == 1 {
			cancel()
		}
		return do(ctx, part)
	})
	if !errors.Is(err, context.Canceled) || r != nil || len(calls) != 2 || plan.cut != 0 {
		t.Fatal(r, err, calls)
	}
}
