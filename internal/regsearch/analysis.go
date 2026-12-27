package regsearch

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"modbus-ai-studio/internal/modbus"
)

// CanResume reports whether snap holds an incomplete Stage 2 scan cursor that can be resumed.
func CanResume(snap Snapshot) bool {
	return snap.Cursor != nil && !snap.Cursor.Complete && len(snap.Spec.Slaves) > 0
}

// Resume continues an interrupted Stage 2 scan from prev.Cursor and merges the remaining
// results cleanly into prev so callers always receive a combined Snapshot.
func Resume(ctx context.Context, c Client, prev Snapshot, timeout time.Duration, progress func(Progress)) (Snapshot, error) {
	if c == nil {
		return prev, errors.New("未连接设备")
	}
	if prev.Cursor == nil {
		return prev, errors.New("当前快照没有断点续扫游标")
	}
	if prev.Cursor.Complete {
		return prev, nil
	}
	spec := prev.Spec
	spec.Resume = prev.Cursor
	if timeout > 0 {
		spec.Timeout = timeout
	}
	if len(prev.SlaveHits) > 0 {
		spec.knownOnline = make(map[byte]bool, len(prev.SlaveHits))
		for _, h := range prev.SlaveHits {
			spec.knownOnline[h.Slave] = true
		}
	}
	if err := spec.Normalize(); err != nil {
		return prev, err
	}
	rest, err := Scan(ctx, c, spec, progress)
	merged := MergeSnapshots(prev, rest)
	return merged, err
}

// DecodeItem represents one local multi-type interpretation of raw register/bit words.
type DecodeItem struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

// DecodeAt decodes the raw register or bit values starting at (slave, area, offset) in snap
// into all common industrial types and byte orders without sending any bus traffic.
func DecodeAt(snap Snapshot, slave byte, area modbus.Area, offset uint16) []DecodeItem {
	// Collect up to 8 consecutive entries (8 bits for coil/DI or 4 words for register areas).
	need := 4
	if isBitArea(area) {
		need = 8
	}
	raws := make([]uint16, 0, need)
	found := make(map[uint16]uint16, need)
	for _, e := range snap.Entries {
		if e.Slave != slave || e.Area != area || e.Status != "ok" {
			continue
		}
		if e.Offset >= offset && int(e.Offset)-int(offset) < need {
			found[e.Offset] = e.Raw
		}
	}
	for i := 0; i < need; i++ {
		if int(offset)+i > 65535 {
			break
		}
		v, ok := found[offset+uint16(i)]
		if !ok {
			break
		}
		raws = append(raws, v)
	}
	if len(raws) == 0 {
		return nil
	}

	if isBitArea(area) {
		state := "0 (OFF)"
		if raws[0] != 0 {
			state = "1 (ON)"
		}
		out := []DecodeItem{
			{Label: "BOOL", Value: state},
			{Label: "Hex", Value: fmt.Sprintf("%02X", raws[0]&1)},
		}
		if len(raws) > 1 {
			var bits strings.Builder
			var mask byte
			for i, b := range raws {
				if b != 0 {
					bits.WriteByte('1')
					mask |= 1 << uint(i)
				} else {
					bits.WriteByte('0')
				}
			}
			out = append(out, DecodeItem{
				Label: fmt.Sprintf("连续 %d 位", len(raws)),
				Value: fmt.Sprintf("%s (0x%02X)", bits.String(), mask),
			})
		}
		return out
	}

	r0 := raws[0]
	s16 := int16(r0)
	out := []DecodeItem{
		{Label: "UINT16", Value: strconv.FormatUint(uint64(r0), 10)},
		{Label: "INT16", Value: strconv.FormatInt(int64(s16), 10)},
		{Label: "Hex", Value: fmt.Sprintf("0x%04X", r0)},
		{Label: "16位二进制", Value: formatBinary16(r0)},
		{Label: "×0.1 / ×0.01", Value: fmt.Sprintf("%.1f / %.2f（无符号 %.1f / %.2f）",
			float64(s16)*0.1, float64(s16)*0.01, float64(r0)*0.1, float64(r0)*0.01)},
		{Label: "ASCII (AB / BA)", Value: fmt.Sprintf("%q / %q",
			printableBytes([]byte{byte(r0 >> 8), byte(r0)}),
			printableBytes([]byte{byte(r0), byte(r0 >> 8)}))},
	}

	if len(raws) >= 2 {
		w2 := raws[:2]
		out = append(out,
			DecodeItem{Label: "UINT32 (ABCD / CDAB)", Value: fmt.Sprintf("%s / %s",
				formatDecodedInt(modbus.TypeUint32, modbus.OrderABCD, w2),
				formatDecodedInt(modbus.TypeUint32, modbus.OrderCDAB, w2))},
			DecodeItem{Label: "INT32 (ABCD / CDAB)", Value: fmt.Sprintf("%s / %s",
				formatDecodedInt(modbus.TypeInt32, modbus.OrderABCD, w2),
				formatDecodedInt(modbus.TypeInt32, modbus.OrderCDAB, w2))},
			DecodeItem{Label: "FLOAT32 (ABCD / CDAB)", Value: fmt.Sprintf("%s / %s",
				formatDecodedFloat(modbus.TypeFloat32, modbus.OrderABCD, w2),
				formatDecodedFloat(modbus.TypeFloat32, modbus.OrderCDAB, w2))},
			DecodeItem{Label: "FLOAT32 (BADC / DCBA)", Value: fmt.Sprintf("%s / %s",
				formatDecodedFloat(modbus.TypeFloat32, modbus.OrderBADC, w2),
				formatDecodedFloat(modbus.TypeFloat32, modbus.OrderDCBA, w2))},
		)
	}

	if len(raws) >= 4 {
		w4 := raws[:4]
		out = append(out,
			DecodeItem{Label: "FLOAT64 (ABCD / CDAB)", Value: fmt.Sprintf("%s / %s",
				formatDecodedFloat(modbus.TypeFloat64, modbus.OrderABCD, w4),
				formatDecodedFloat(modbus.TypeFloat64, modbus.OrderCDAB, w4))},
			DecodeItem{Label: "4字 ASCII (AB)", Value: fmt.Sprintf("%q",
				printableBytes(modbus.RegistersToBytes(w4)))},
		)
	}
	return out
}

func formatBinary16(v uint16) string {
	s := fmt.Sprintf("%016b", v)
	return s[0:4] + " " + s[4:8] + " " + s[8:12] + " " + s[12:16]
}

func printableBytes(b []byte) string {
	out := make([]byte, len(b))
	for i, c := range b {
		if c >= 0x20 && c <= 0x7e {
			out[i] = c
		} else {
			out[i] = '.'
		}
	}
	return string(out)
}

func formatDecodedInt(dt modbus.DataType, ord modbus.ByteOrder, regs []uint16) string {
	v, err := modbus.DecodeRaw(dt, ord, regs)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return "—"
	}
	return strconv.FormatFloat(v, 'f', 0, 64)
}

func formatDecodedFloat(dt modbus.DataType, ord modbus.ByteOrder, regs []uint16) string {
	v, err := modbus.DecodeRaw(dt, ord, regs)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return "NaN/Inf"
	}
	return strconv.FormatFloat(v, 'g', 6, 64)
}

// SortFilterView stably sorts Candidates, Entries, and Spans in view by sortBy
// ("addr" | "slave" | "area" | "type" | "value" | "hex" | "note") in ascending or descending order.
func SortFilterView(view *FilterView, sortBy string, desc bool) {
	if view == nil {
		return
	}
	key := strings.ToLower(strings.TrimSpace(sortBy))
	if key == "" {
		key = "addr"
	}
	flip := func(c int) int {
		if desc {
			return -c
		}
		return c
	}

	sort.SliceStable(view.Candidates, func(i, j int) bool {
		a, b := view.Candidates[i], view.Candidates[j]
		var c int
		switch key {
		case "slave":
			c = cmp.Compare(a.Slave, b.Slave)
		case "area":
			c = cmp.Compare(a.Area, b.Area)
		case "type":
			c = cmp.Compare(string(a.Type)+" "+string(a.Order), string(b.Type)+" "+string(b.Order))
		case "value":
			if a.HasNumeric && b.HasNumeric {
				c = cmp.Compare(a.Value, b.Value)
			} else if a.HasNumeric != b.HasNumeric {
				if a.HasNumeric {
					c = -1
				} else {
					c = 1
				}
			} else {
				c = cmp.Compare(a.ValueText, b.ValueText)
			}
		case "hex":
			c = cmp.Compare(a.Hex, b.Hex)
		case "note", "changed":
			c = cmp.Compare(boolRank(a.Changed), boolRank(b.Changed))
		default: // "addr"
			c = cmpAddr(a.Slave, a.Area, a.Offset, b.Slave, b.Area, b.Offset)
		}
		if c == 0 {
			c = cmpAddr(a.Slave, a.Area, a.Offset, b.Slave, b.Area, b.Offset)
		}
		return flip(c) < 0
	})

	sort.SliceStable(view.Entries, func(i, j int) bool {
		a, b := view.Entries[i], view.Entries[j]
		var c int
		switch key {
		case "slave":
			c = cmp.Compare(a.Slave, b.Slave)
		case "area":
			c = cmp.Compare(a.Area, b.Area)
		case "value", "hex":
			c = cmp.Compare(a.Raw, b.Raw)
		case "note", "changed":
			c = cmp.Compare(boolRank(a.Changed), boolRank(b.Changed))
		default: // "addr" | "type"
			c = cmpAddr(a.Slave, a.Area, a.Offset, b.Slave, b.Area, b.Offset)
		}
		if c == 0 {
			c = cmpAddr(a.Slave, a.Area, a.Offset, b.Slave, b.Area, b.Offset)
		}
		return flip(c) < 0
	})

	sort.SliceStable(view.Spans, func(i, j int) bool {
		a, b := view.Spans[i], view.Spans[j]
		var c int
		switch key {
		case "slave":
			c = cmp.Compare(a.Slave, b.Slave)
		case "area":
			c = cmp.Compare(a.Area, b.Area)
		case "type", "note":
			c = cmp.Compare(string(a.State), string(b.State))
		case "value":
			c = cmp.Compare(a.Count, b.Count)
		case "hex":
			c = cmp.Compare(a.ExcCode, b.ExcCode)
		default:
			c = cmpAddr(a.Slave, a.Area, a.Start, b.Slave, b.Area, b.Start)
		}
		if c == 0 {
			c = cmpAddr(a.Slave, a.Area, a.Start, b.Slave, b.Area, b.Start)
		}
		return flip(c) < 0
	})
}

func cmpAddr(s1 byte, a1 modbus.Area, o1 uint16, s2 byte, a2 modbus.Area, o2 uint16) int {
	if s1 != s2 {
		return cmp.Compare(s1, s2)
	}
	if a1 != a2 {
		return cmp.Compare(a1, a2)
	}
	return cmp.Compare(o1, o2)
}

func boolRank(b bool) int {
	if b {
		return 0
	}
	return 1
}

// UniqueSlaves returns the sorted unique Slave IDs present in snap.
func UniqueSlaves(snap Snapshot) []byte {
	seen := make(map[byte]struct{})
	for _, h := range snap.SlaveHits {
		seen[h.Slave] = struct{}{}
	}
	for _, e := range snap.Entries {
		seen[e.Slave] = struct{}{}
	}
	for _, sp := range snap.Spans {
		seen[sp.Slave] = struct{}{}
	}
	out := make([]byte, 0, len(seen))
	for s := range seen {
		out = append(out, s)
	}
	slices.Sort(out)
	return out
}

// UniqueAreas returns the sorted unique Modbus areas present in snap.
func UniqueAreas(snap Snapshot) []modbus.Area {
	seen := make(map[modbus.Area]struct{})
	for _, e := range snap.Entries {
		if isValidArea(e.Area) {
			seen[e.Area] = struct{}{}
		}
	}
	for _, sp := range snap.Spans {
		if isValidArea(sp.Area) {
			seen[sp.Area] = struct{}{}
		}
	}
	out := make([]modbus.Area, 0, len(seen))
	for a := range seen {
		out = append(out, a)
	}
	slices.Sort(out)
	return out
}

// ReadWindowPlan describes a contiguous Modbus read window synthesized from filtered results.
type ReadWindowPlan struct {
	Name     string           `json:"name"`
	Slave    byte             `json:"slave"`
	Area     modbus.Area      `json:"area"`
	AreaName string           `json:"areaName"`
	Function byte             `json:"function"`
	Start    uint16           `json:"start"`
	Count    int              `json:"count"`
	Type     modbus.DataType  `json:"type,omitempty"`
	Order    modbus.ByteOrder `json:"order,omitempty"`
	Scale    float64          `json:"scale,omitempty"`
}

// BuildReadPlans merges readable items in view into compact contiguous read windows
// (bounded by Modbus protocol limits: 125 regs or 2000 bits per window) up to maxWindows.
func BuildReadPlans(view FilterView, maxWindows int) []ReadWindowPlan {
	if view.Filter.ErrorsOnly {
		return nil
	}
	if maxWindows <= 0 {
		maxWindows = 16
	}
	type item struct {
		slave byte
		area  modbus.Area
		start uint32
		end   uint32
		cand  *Candidate
	}
	var items []item
	if len(view.Candidates) > 0 {
		for i := range view.Candidates {
			c := &view.Candidates[i]
			w := uint32(max(1, CandidateWordWidth(*c)))
			end := min(uint32(65536), uint32(c.Offset)+w)
			items = append(items, item{slave: c.Slave, area: c.Area, start: uint32(c.Offset), end: end, cand: c})
		}
	} else {
		for _, e := range view.Entries {
			if e.Status != "ok" {
				continue
			}
			items = append(items, item{slave: e.Slave, area: e.Area, start: uint32(e.Offset), end: uint32(e.Offset) + 1})
		}
	}
	if len(items) == 0 {
		return nil
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].slave != items[j].slave {
			return items[i].slave < items[j].slave
		}
		if items[i].area != items[j].area {
			return items[i].area < items[j].area
		}
		if items[i].start != items[j].start {
			return items[i].start < items[j].start
		}
		return items[i].end < items[j].end
	})

	type group struct {
		slave byte
		area  modbus.Area
		start uint32
		end   uint32
		count int
		first *Candidate
	}
	var groups []group
	for _, it := range items {
		maxSpan := uint32(MaxChunkRegs)
		maxGap := uint32(4)
		if isBitArea(it.area) {
			maxSpan = uint32(DefaultChunkBits)
			maxGap = 32
		}
		if len(groups) > 0 {
			g := &groups[len(groups)-1]
			if g.slave == it.slave && g.area == it.area {
				newEnd := max(g.end, it.end)
				if it.start <= g.end+maxGap && newEnd-g.start <= maxSpan {
					g.end = newEnd
					g.count++
					continue
				}
			}
		}
		groups = append(groups, group{
			slave: it.slave,
			area:  it.area,
			start: it.start,
			end:   it.end,
			count: 1,
			first: it.cand,
		})
	}

	if len(groups) > maxWindows {
		groups = groups[:maxWindows]
	}
	plans := make([]ReadWindowPlan, 0, len(groups))
	for _, g := range groups {
		cnt := int(g.end - g.start)
		p := ReadWindowPlan{
			Name:     fmt.Sprintf("发现 S%d %s", g.slave, modbus.ReferenceSpan(g.area, uint16(g.start), cnt)),
			Slave:    g.slave,
			Area:     g.area,
			AreaName: areaName(g.area),
			Function: byte(g.area.ReadFunction()),
			Start:    uint16(g.start),
			Count:    cnt,
			Type:     modbus.TypeUint16,
		}
		if isBitArea(g.area) {
			p.Type = modbus.TypeBool
		} else if g.count == 1 && g.first != nil {
			p.Type = g.first.Type
			p.Order = g.first.Order
			p.Scale = g.first.Scale
		}
		plans = append(plans, p)
	}
	return plans
}

// FormatElapsedAndETA formats elapsed duration and estimated remaining time from progress units.
func FormatElapsedAndETA(elapsed time.Duration, done, total int) string {
	if elapsed < 0 {
		elapsed = 0
	}
	out := "已用 " + formatCompactDuration(elapsed)
	if done > 0 && total > done && elapsed >= 500*time.Millisecond {
		rem := time.Duration(float64(elapsed) * float64(total-done) / float64(done))
		if rem > 0 {
			out += " · 预计剩余 " + formatCompactDuration(rem)
		}
	}
	return out
}

func formatCompactDuration(d time.Duration) string {
	secs := int(d.Round(time.Second) / time.Second)
	if secs < 60 {
		return fmt.Sprintf("%ds", secs)
	}
	m, s := secs/60, secs%60
	if m < 60 {
		return fmt.Sprintf("%dm%02ds", m, s)
	}
	h, m := m/60, m%60
	return fmt.Sprintf("%dh%02dm", h, m)
}
