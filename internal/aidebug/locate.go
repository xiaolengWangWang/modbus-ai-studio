package aidebug

import (
	"context"
	"errors"
	"fmt"
	"modbus-ai-studio/internal/modbus"
	"modbus-ai-studio/internal/probe"
)

// Split only on exception 02. A failed batch alone never identifies a bad word.
func (t *Tools) locate(ctx context.Context, d probe.Def) map[string]any {
	limit := min(RequestLimit, t.requests+40)
	var confirmed, uncertain []string
	var offsets []int
	incomplete := false
	read := func(off, n int) error {
		_, err := t.Do(ctx, modbus.Request{Slave: d.Slave, Function: d.Function, Address: uint16(off), Quantity: uint16(n)})
		return err
	}
	illegal := func(err error) bool {
		ex, ok := modbus.AsException(err)
		return ok && ex.Code == modbus.ExceptionIllegalDataAddress
	}
	var visit func(int, int)
	visit = func(off, n int) {
		if incomplete {
			return
		}
		if t.requests >= limit || ctx.Err() != nil || t.blocked != nil {
			incomplete = true
			return
		}
		err := read(off, n)
		if err == nil {
			return
		}
		ref := fmt.Sprintf("%s (偏移 %d, 长度 %d)", modbus.Reference(modbus.AreaOf(d.Function), uint16(off)), off, n)
		if !illegal(err) {
			status := "通信或设备异常"
			if errors.Is(err, modbus.ErrTimeout) {
				status = "超时"
				incomplete = true
			}
			uncertain = append(uncertain, ref+" "+status)
			return
		}
		if n > 1 {
			visit(off, n/2)
			visit(off+n/2, n-n/2)
			return
		}
		if t.requests >= limit {
			incomplete = true
			uncertain = append(uncertain, ref+" 未复读")
			return
		}
		again := read(off, 1)
		if illegal(again) {
			confirmed = append(confirmed, ref)
			offsets = append(offsets, off)
		} else {
			uncertain = append(uncertain, ref+" 未重现 02")
			if errors.Is(again, modbus.ErrTimeout) {
				incomplete = true
			}
		}
	}
	for i := 0; i < d.Qty && !incomplete; i += 32 {
		visit(int(d.Start)+i, min(32, d.Qty-i))
	}
	t.reports = append(t.reports, fmt.Sprintf("站号 %d FC%02d · 偏移 %d–%d · 两次单读异常 02 %v · 待核对 %v · 未完成 %t", d.Slave, d.Function, d.Start, int(d.Start)+d.Qty-1, confirmed, uncertain, incomplete))
	return map[string]any{"repeated_single_02": confirmed, "confirmed_offsets": offsets, "uncertain": uncertain, "incomplete": incomplete, "note": "批量成功不能确认每个单点可读。未重现时需检查批量长度与跨段限制。"}
}
