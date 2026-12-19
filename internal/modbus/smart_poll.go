package modbus

import "context"

// SplitBoundary returns the closest safe point boundary to the midpoint.
// A zero boundary leaves the original request and retry policy unchanged.
func SplitBoundary(n int, safe func(int) bool) uint16 {
	if n < 2 || n > MaxReadRegisters {
		return 0
	}
	best := 0
	for i := 1; i < n; i++ {
		if min(i, n-i) > min(best, n-best) && safe(i) {
			best = i
		}
	}
	return uint16(best)
}

// SmartPlan belongs to one polling loop, never to the entire bus.
type SmartPlan struct {
	slave byte
	fn    FunctionCode
	addr  uint16
	qty   uint16
	cut   uint16
}

func (p *SmartPlan) Read(ctx context.Context, req Request, cut uint16, do func(context.Context, Request) (*Response, error)) (*Response, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if cut == 0 || cut >= req.Quantity || req.Quantity > MaxReadRegisters ||
		int(req.Address)+int(req.Quantity) > 65536 ||
		(req.Function != FuncReadHoldingRegisters && req.Function != FuncReadInputRegisters) {
		*p = SmartPlan{}
		return do(ctx, req)
	}
	key := SmartPlan{req.Slave, req.Function, req.Address, req.Quantity, cut}
	cached := *p == key
	*p = SmartPlan{}
	if !cached {
		resp, err := do(ctx, req)
		ex, ok := AsException(err)
		if !ok || ex == nil || ex.Code != ExceptionIllegalDataAddress || ex.Function != req.Function {
			return resp, err
		}
	}
	// One bounded split. Never publish a partial read or recurse on failures.
	a, b := req, req
	a.Quantity = cut
	b.Address += cut
	b.Quantity -= cut
	out := &Response{Function: req.Function, Registers: make([]uint16, 0, req.Quantity)}
	for _, part := range []Request{a, b} {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		r, err := do(ctx, part)
		if err != nil {
			return nil, err
		}
		if r == nil || r.Function != req.Function || len(r.Registers) != int(part.Quantity) {
			return nil, ErrMismatch
		}
		out.Registers = append(out.Registers, r.Registers...)
	}
	*p = key
	return out, nil
}
