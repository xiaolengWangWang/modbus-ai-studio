// Package aidebug binds model requests to a user-approved Modbus read scope.
package aidebug

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"modbus-ai-studio/internal/ai"
	"modbus-ai-studio/internal/modbus"
	"modbus-ai-studio/internal/points"
	"modbus-ai-studio/internal/probe"
	"modbus-ai-studio/internal/regsearch"
	"modbus-ai-studio/internal/slavescan"
)

const RequestLimit = 96

type Scope struct {
	From     int                 `json:"from_slave"`
	To       int                 `json:"to_slave"`
	Function modbus.FunctionCode `json:"function"`
	Start    int                 `json:"first_offset"`
	End      int                 `json:"last_offset"`
	Values   bool                `json:"allow_values"`
}

func (s Scope) Valid() bool {
	return s.From >= 1 && s.To >= s.From && s.To <= 255 && s.To-s.From < 32 && s.Function.IsRead() && s.Start >= 0 && s.End >= s.Start && s.End <= 65535
}

type Tools struct {
	reports  []string
	table    map[uint16][]points.Point
	points   map[byte]map[uint16]regsearch.RegisterEntry
	scope    Scope
	client   probe.Client
	requests int
	blocked  error
	reads    map[probe.Def][]uint16
}

func New(s Scope, c probe.Client) *Tools {
	return &Tools{points: make(map[byte]map[uint16]regsearch.RegisterEntry), scope: s, client: c, reads: make(map[probe.Def][]uint16)}
}
func (t *Tools) Scope() Scope      { return t.scope }
func (t *Tools) Mode() modbus.Mode { return t.client.Mode() }

var outside = errors.New("超出本次授权范围，已阻止请求")

func (t *Tools) Do(ctx context.Context, r modbus.Request) (*modbus.Response, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if t.blocked != nil {
		return nil, t.blocked
	}
	s := t.scope
	if !s.Valid() || int(r.Slave) < s.From || int(r.Slave) > s.To || r.Function != s.Function || int(r.Address) < s.Start || r.Quantity == 0 || r.Quantity > 32 || int(r.Address)+int(r.Quantity)-1 > s.End || len(r.Values)+len(r.Bits) != 0 {
		t.blocked = outside
		return nil, t.blocked
	}
	if t.requests >= RequestLimit {
		t.blocked = errors.New("已达到本次只读请求上限")
		return nil, t.blocked
	}
	t.requests++
	r.NoRetry = true
	resp, err := t.client.Do(ctx, r)
	if errors.Is(err, modbus.ErrConnection) {
		t.blocked = errors.New("连接已断开，已停止自主调试")
	}
	if err == nil && (resp == nil || (r.Function <= 2 && len(resp.Bits) != int(r.Quantity)) || (r.Function >= 3 && len(resp.Registers) != int(r.Quantity))) {
		t.blocked = errors.New("读取响应长度异常，已停止自主调试")
		return nil, t.blocked
	}
	return resp, err
}

func (t *Tools) Run(ctx context.Context, a ai.ToolCall) (any, error) {
	s := t.scope
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if !s.Valid() || !a.Valid() || a.Tool == "panel" || a.Tool == "apply" {
		return nil, outside
	}
	if a.Tool == "find" || a.Tool == "changes" {
		if !s.Values || a.Slave < s.From || a.Slave > s.To {
			return nil, outside
		}
		return t.match(ctx, a)
	}
	if *a.Offset < s.Start || *a.Offset+a.Count-1 > s.End || (a.Tool != "stations" && (a.Slave < s.From || a.Slave > s.To)) || (!s.Values && (a.Tool == "decode" || a.Tool == "compare")) {
		return nil, outside
	}
	if t.blocked != nil {
		return nil, t.blocked
	}
	if a.Tool != "watch" && !regsearch.WaitForFeedback(ctx, a.WaitMS) {
		return nil, ctx.Err()
	}
	start := time.Now()
	before := t.requests
	result := map[string]any{}
	d := probe.Def{Slave: byte(a.Slave), Function: s.Function, Start: uint16(*a.Offset), Qty: a.Count}
	area := modbus.AreaOf(s.Function)
	switch a.Tool {
	case "locate":
		result = t.locate(ctx, d)
	case "watch":
		result = t.watch(ctx, d, max(100, a.WaitMS))
	case "stations":
		scan, err := slavescan.ScanDetailed(ctx, t, s.From, s.To, 500*time.Millisecond, []slavescan.Probe{{Function: s.Function, Address: d.Start}}, nil)
		if err != nil {
			return nil, errors.New("站号搜索中断")
		}
		hits := []map[string]any{}
		for _, h := range scan.Hits {
			hits = append(hits, map[string]any{"slave": h.ID, "normal": h.Err == nil, "reply": h.Note(), "rtt_ms": h.RTT.Milliseconds()})
		}
		result["answered"], result["no_response"], result["inconclusive"] = hits, scan.NoResponse, scan.Inconclusive
	case "search":
		snap, err := regsearch.Scan(ctx, t, regsearch.SearchSpec{Slaves: []byte{d.Slave}, Areas: []modbus.Area{area}, Mode: regsearch.ModeSegmented, Ranges: []regsearch.AddrRange{{Start: d.Start, Count: d.Qty}}, Strategy: regsearch.StrategyExact, Timeout: time.Second}, nil)
		if err != nil {
			return nil, errors.New("寄存器搜索中断")
		}
		t.AddPoints(snap.Entries)
		spans := make([]map[string]any, 0, len(snap.Spans))
		for _, sp := range snap.Spans {
			spans = append(spans, map[string]any{"start": sp.Start, "end": sp.End, "status": sp.State, "exception": sp.ExcCode})
		}
		result["spans"], result["readable"], result["skipped"] = spans, len(snap.Entries), len(snap.Summary.SkippedSlaves) > 0
	case "probe", "verify":
		var states []int8
		var err error
		if a.Tool == "verify" {
			states, err = probe.Units(ctx, t, d, probe.ModeSingle, nil, func(int) {})
		} else {
			states, err = probe.Locate(ctx, t, d, func(int) {})
		}
		if err != nil {
			result["incomplete"] = true
		}
		report, _, _ := probe.OutputFor(d, states, nil)
		result["diagnosis"] = report.Text
	case "decode":
		words, ok := t.reads[d]
		if !ok {
			result["status"] = "需要先 read 相同区间"
			break
		}
		snap := regsearch.Snapshot{}
		for i, w := range words {
			snap.Entries = append(snap.Entries, regsearch.RegisterEntry{Slave: d.Slave, Area: area, Offset: d.Start + uint16(i), Status: "ok", Raw: w})
		}
		result["interpretations"] = regsearch.DecodeAt(snap, d.Slave, area, d.Start)
	case "read", "compare":
		old, ok := t.reads[d]
		if a.Tool == "compare" && !ok {
			result["status"] = "需要先 read 相同区间"
			break
		}
		resp, err := t.Do(ctx, modbus.Request{Slave: d.Slave, Function: d.Function, Address: d.Start, Quantity: uint16(d.Qty)})
		if err != nil {
			result["status"] = "通信错误"
			if ex, ok := modbus.AsException(err); ok {
				result["status"] = fmt.Sprintf("异常 %02X", byte(ex.Code))
			} else if errors.Is(err, modbus.ErrTimeout) {
				result["status"] = "超时"
			}
			break
		}
		result["status"] = "正常响应"
		if !s.Values {
			break
		}
		words := responseWords(resp)
		t.remember(d, words, old)
		if a.Tool == "compare" {
			changes := []map[string]any{}
			for i, w := range words {
				if w != old[i] {
					changes = append(changes, map[string]any{"offset": *a.Offset + i, "before": old[i], "after": w, "bits": regsearch.BitLabel(w ^ old[i])})
				}
			}
			result["changes"] = changes
		}
		result["words"] = words
		t.checkSample(d, words, result)
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if t.blocked != nil {
		return nil, t.blocked
	}
	result["requests"] = t.requests - before
	result["remaining_requests"] = RequestLimit - t.requests
	result["elapsed_ms"] = time.Since(start).Milliseconds()
	return result, nil
}

// AddPoints keeps only numeric fields in scope. File-provided labels and
// error text must never be sent as tool evidence.
func (t *Tools) AddPoints(entries []regsearch.RegisterEntry) {
	s := t.scope
	if !s.Values || !s.Valid() {
		return
	}
	for _, e := range entries {
		if e.Status != "ok" || e.Area != modbus.AreaOf(s.Function) || int(e.Slave) < s.From || int(e.Slave) > s.To || int(e.Offset) < s.Start || int(e.Offset) > s.End {
			continue
		}
		if t.points[e.Slave] == nil {
			t.points[e.Slave] = make(map[uint16]regsearch.RegisterEntry)
		}
		e.Ref = modbus.Reference(e.Area, e.Offset)
		e.AreaName, e.Error = "", ""
		t.points[e.Slave][e.Offset] = e
	}
}

// Refresh only contiguous runs already present in the approved snapshot.
// Reserve reads for independent candidate verification. Unrefreshed rows may
// still suggest a candidate, but never establish a match without a fresh read.
func (t *Tools) refreshPoints(ctx context.Context, rows []regsearch.RegisterEntry) (int, error) {
	budget := min(12, (RequestLimit-t.requests)/2)
	refreshed := 0
	for len(rows) > 0 && budget > 0 {
		first := rows[0]
		n := 1
		for n < len(rows) && n < 32 && int(rows[n].Offset) == int(first.Offset)+n {
			n++
		}
		resp, err := t.Do(ctx, modbus.Request{Slave: first.Slave, Function: t.scope.Function, Address: first.Offset, Quantity: uint16(n)})
		if ctx.Err() != nil {
			return refreshed, ctx.Err()
		}
		if t.blocked != nil {
			return refreshed, t.blocked
		}
		if err == nil {
			for i, w := range responseWords(resp) {
				rows[i].Raw = w
			}
			refreshed += n
		} else if errors.Is(err, modbus.ErrTimeout) {
			break
		}
		budget--
		rows = rows[n:]
	}
	return refreshed, nil
}

func (t *Tools) match(ctx context.Context, a ai.ToolCall) (any, error) {
	points := t.points[byte(a.Slave)]
	if len(points) == 0 {
		return map[string]any{"status": "无可用本地数据，请先 search 或使用搜索寄存器的快照"}, nil
	}
	rows := make([]regsearch.RegisterEntry, 0, len(points))
	for i := t.scope.Start; i <= t.scope.End; i++ {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if e, ok := points[uint16(i)]; ok && (a.Tool == "find" || e.Changed || e.ToggleMask != 0) {
			rows = append(rows, e)
		}
	}
	if a.Tool == "changes" {
		changes := []map[string]any{}
		for _, e := range rows[:min(12, len(rows))] {
			mask := e.ToggleMask
			if mask == 0 && e.PrevRaw != nil {
				mask = e.Raw ^ *e.PrevRaw
			}
			changes = append(changes, map[string]any{"offset": e.Offset, "reference": e.Ref, "before": e.PrevRaw, "after": e.Raw, "bit_mask": mask, "net_changed": e.PrevRaw != nil && *e.PrevRaw != e.Raw})
		}
		return map[string]any{"changes": changes, "total": len(rows), "requests": 0}, nil
	}
	before := t.requests
	refreshed, err := t.refreshPoints(ctx, rows)
	if err != nil {
		return nil, err
	}
	// Recheck a short list using the exact same width, order and multiplier.
	// Reuse a physical read across equivalent interpretations of the same words.
	tol := math.Max(a.Tolerance, math.Abs(*a.Target)*1e-12)
	hits, capped := regsearch.MatchEntries(rows, regsearch.Query{Kind: regsearch.QueryNumber, Target: *a.Target, Tolerance: tol, TryCommonScales: true}, 1024)
	capped = capped || refreshed < len(rows)
	type key struct {
		off   uint16
		width int
	}
	reads := map[key]*modbus.Response{}
	matches := []map[string]any{}
	addresses := map[uint16]bool{}
	var lines []string
	for _, h := range hits {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		k := key{h.Offset, regsearch.CandidateWordWidth(h)}
		resp, seen := reads[k]
		if !seen {
			if len(reads) >= 12 || t.requests >= RequestLimit {
				capped = true
				break
			}
			var err error
			resp, err = t.Do(ctx, modbus.Request{Slave: h.Slave, Function: t.scope.Function, Address: h.Offset, Quantity: uint16(k.width)})
			if t.blocked != nil {
				return nil, t.blocked
			}
			if err != nil {
				resp = nil
				capped = true
			}
			reads[k] = resp
		}
		if resp == nil {
			continue
		}
		var n float64
		if t.scope.Function <= 2 {
			if resp.Bits[0] {
				n = 1
			}
		} else {
			v, err := modbus.DecodeRaw(h.Type, h.Order, resp.Registers)
			if err != nil {
				continue
			}
			n = v * h.Scale
		}
		if math.IsNaN(n) || math.IsInf(n, 0) || math.Abs(n-*a.Target) > tol {
			continue
		}
		addresses[h.Offset] = true
		matches = append(matches, map[string]any{"offset": h.Offset, "reference": h.Ref, "type": h.Type, "order": h.Order, "scale": h.Scale, "value": n, "width": k.width})
		lines = append(lines, fmt.Sprintf("- Slave %d · FC%02d · %s（偏移 %d，长度 %d）· %s %s × %g · 复读 %g", h.Slave, byte(t.scope.Function), h.Ref, h.Offset, k.width, h.Type, h.Order, h.Scale, n))
		if len(matches) >= 12 {
			capped = true
			break
		}
	}
	note := "无复读吻合地址。请核对现场值、时间和数据区。"
	if len(addresses) > 0 {
		note = "数值吻合，测点含义仍需独立验证。"
	}
	if len(addresses) > 1 {
		note = "多个地址吻合，请在现场值改变后再次验证。"
	}
	note += fmt.Sprintf(" 本轮刷新 %d/%d 个快照点，分批读取不能证明实时唯一。", refreshed, len(rows))
	if capped {
		note += " 只验证了部分候选。"
	}
	t.reports = append(t.reports, fmt.Sprintf("目标 %g ± %g · %d 个地址 · %s\n%s", *a.Target, a.Tolerance, len(addresses), note, strings.Join(lines, "\n")))
	return map[string]any{"verified_matches": matches, "distinct_addresses": len(addresses), "points": len(points), "refreshed": refreshed, "partial": capped, "requests": t.requests - before, "note": note}, ctx.Err()
}

func (t *Tools) Report() string {
	if len(t.reports) == 0 {
		return "本轮没有完成数值寻点复核。"
	}
	return strings.Join(t.reports, "\n\n")
}

func responseWords(resp *modbus.Response) []uint16 {
	words := append([]uint16(nil), resp.Registers...)
	for _, bit := range resp.Bits {
		if bit {
			words = append(words, 1)
		} else {
			words = append(words, 0)
		}
	}
	return words
}

// remember makes the last successful sample available to decode, changes and find.
func (t *Tools) remember(d probe.Def, words, baseline []uint16) {
	if !t.scope.Values {
		return
	}
	t.reads[d] = words
	entries := make([]regsearch.RegisterEntry, len(words))
	for i, w := range words {
		e := regsearch.RegisterEntry{Slave: d.Slave, Area: modbus.AreaOf(d.Function), Offset: d.Start + uint16(i), Status: "ok", Raw: w}
		if len(baseline) == len(words) {
			e.PrevRaw = &baseline[i]
			e.Changed = w != baseline[i]
		}
		entries[i] = e
	}
	t.AddPoints(entries)
}

func (t *Tools) watch(ctx context.Context, d probe.Def, delay int) map[string]any {
	started := time.Now()
	var first []uint16
	masks := make([]uint16, d.Qty)
	firstChange := make(map[uint16]int64)
	var samples []map[string]any
	good, failures := 0, 0
	for i := 0; i < 5 && t.requests < RequestLimit; i++ {
		if i > 0 && !regsearch.WaitForFeedback(ctx, delay) {
			break
		}
		start := time.Now()
		resp, err := t.Do(ctx, modbus.Request{Slave: d.Slave, Function: d.Function, Address: d.Start, Quantity: uint16(d.Qty)})
		if t.blocked != nil || ctx.Err() != nil {
			break
		}
		elapsed := time.Since(started).Milliseconds()
		row := map[string]any{"at_ms": elapsed, "rtt_ms": time.Since(start).Milliseconds()}
		if err != nil {
			failures++
			row["status"] = "通信错误"
			if errors.Is(err, modbus.ErrTimeout) {
				row["status"] = "超时"
			} else if ex, ok := modbus.AsException(err); ok {
				row["status"] = fmt.Sprintf("异常 %02X", byte(ex.Code))
			}
		} else {
			good++
			failures = 0
			row["status"] = "正常响应"
			if t.scope.Values {
				words := responseWords(resp)
				if first == nil {
					first = words
				}
				t.remember(d, words, first)
				row["words"] = words
				if i == 4 {
					t.checkSample(d, words, row)
				}
				changes := []uint16{}
				for j, v := range words {
					off := d.Start + uint16(j)
					if v != first[j] {
						changes = append(changes, off)
						if masks[j] == 0 {
							firstChange[off] = elapsed
						}
						masks[j] |= v ^ first[j]
					}
					if masks[j] != 0 {
						e := t.points[d.Slave][off]
						e.ToggleMask = masks[j]
						t.points[d.Slave][off] = e
					}
				}
				row["changed_offsets"] = changes
			}
		}
		samples = append(samples, row)
		if failures >= 3 {
			break
		}
	}
	t.reports = append(t.reports, fmt.Sprintf("站号 %d · FC%02d · 偏移 %d–%d · 采样成功 %d/%d 次", d.Slave, d.Function, d.Start, int(d.Start)+d.Qty-1, good, len(samples)))
	out := map[string]any{"samples": samples, "success": good, "incomplete": len(samples) < 5, "interval_ms": delay}
	if len(firstChange) > 0 {
		out["first_change_ms"] = firstChange
		for i, mask := range masks {
			if mask == 0 {
				continue
			}
			off := d.Start + uint16(i)
			e := t.points[d.Slave][off]
			state := "末值与初值不同"
			if e.Raw == first[i] {
				state = "已恢复初值"
			}
			t.reports = append(t.reports, fmt.Sprintf("偏移 %d · 首次变化 %d ms · 翻转位 0x%04X · %s", off, firstChange[off], mask, state))
		}
	}
	return out
}

// UseTable installs numeric definitions for local checks. No names or enum labels enter evidence.
func (t *Tools) UseTable(ps []points.Point) {
	if !t.scope.Values {
		return
	}
	t.table = map[uint16][]points.Point{}
	for _, p := range ps {
		if p.Area != modbus.AreaOf(t.scope.Function) || p.Type == points.TypeString || p.Normalize() != nil {
			continue
		}
		t.table[p.Offset] = append(t.table[p.Offset], p)
	}
}
func (t *Tools) checkSample(d probe.Def, words []uint16, result map[string]any) {
	if t.table == nil || !t.scope.Values {
		return
	}
	checked := 0
	var issues []string
	for i := range words {
		for _, p := range t.table[d.Start+uint16(i)] {
			if i+p.Regs() > len(words) {
				continue
			}
			checked++
			v, ok, err := p.Value(words[i : i+p.Regs()])
			reason := ""
			if err != nil || !ok || math.IsNaN(v) || math.IsInf(v, 0) {
				reason = "解码异常，检查类型和字节序"
			} else if lo, hi, has := p.Limits(); has && (v < lo || v > hi) {
				reason = "超出点表配置限值，需核对倍率与量程"
			}
			if reason != "" && len(issues) < 12 {
				issues = append(issues, p.Ref()+" "+reason)
			}
		}
	}
	result["sample_audit"] = map[string]any{"checked": checked, "first_12_issues": issues}
	t.reports = append(t.reports, fmt.Sprintf("站号 %d · 核对 %d 个完整测点 · 疑点（最多 12 项）%v", d.Slave, checked, issues))
}
