package regsearch

import (
	"encoding/hex"
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"modbus-ai-studio/internal/modbus"
)

// CommonScales are tried when Query.TryCommonScales is enabled.
var CommonScales = []float64{1, 0.1, 0.01, 0.001, 10, 100}

var defaultNumericTypes = []modbus.DataType{
	modbus.TypeUint16,
	modbus.TypeInt16,
	modbus.TypeUint32,
	modbus.TypeInt32,
	modbus.TypeFloat32,
}

// MatchEntries evaluates q offline over readable RegisterEntry records.
// Returns matched candidates (sorted by Delta, Slave, Area, Offset) and whether maxCandidates truncated output.
func MatchEntries(entries []RegisterEntry, q Query, maxCandidates int) ([]Candidate, bool) {
	if maxCandidates <= 0 {
		maxCandidates = DefaultMaxCandidates
	}
	if err := q.Normalize(); err != nil {
		return nil, false
	}

	type groupKey struct {
		slave byte
		area  modbus.Area
	}
	groups := make(map[groupKey][]RegisterEntry)
	var keys []groupKey
	for _, e := range entries {
		if e.Status != "ok" {
			continue
		}
		k := groupKey{e.Slave, e.Area}
		if _, ok := groups[k]; !ok {
			keys = append(keys, k)
		}
		groups[k] = append(groups[k], e)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].slave != keys[j].slave {
			return keys[i].slave < keys[j].slave
		}
		return keys[i].area < keys[j].area
	})

	var hexNeedle []byte
	if q.Kind == QueryHex {
		cleaned := strings.NewReplacer(" ", "", "\t", "", "0x", "", "0X", "", "-", "", ":", "").Replace(q.Hex)
		if len(cleaned) == 0 || len(cleaned)%2 != 0 {
			return nil, false
		}
		b, err := hex.DecodeString(cleaned)
		if err != nil || len(b) == 0 {
			return nil, false
		}
		hexNeedle = b
	}
	lowerNeedle := strings.ToLower(q.Needle)

	types := q.Types
	if len(types) == 0 {
		types = defaultNumericTypes
	}
	scales := []float64{1}
	if q.TryCommonScales {
		scales = CommonScales
	}
	// Precompute allowed byte orders per numeric type once outside the per-register hot loop.
	type typeOrders struct {
		dt     modbus.DataType
		width  int
		orders []modbus.ByteOrder
	}
	numericPlans := make([]typeOrders, 0, len(types))
	for _, dt := range types {
		if w := dt.Registers(); w > 0 {
			numericPlans = append(numericPlans, typeOrders{
				dt:     dt,
				width:  w,
				orders: ordersFor(dt, q.Orders),
			})
		}
	}

	var out []Candidate
	truncated := false
	add := func(c Candidate) bool {
		if len(out) >= maxCandidates {
			truncated = true
			return false
		}
		out = append(out, c)
		return true
	}

	for _, k := range keys {
		list := groups[k]
		sort.Slice(list, func(i, j int) bool { return list[i].Offset < list[j].Offset })
		// Deduplicate by offset, keeping the latest record.
		dedup := list[:0]
		for _, e := range list {
			if n := len(dedup); n > 0 && dedup[n-1].Offset == e.Offset {
				dedup[n-1] = e
			} else {
				dedup = append(dedup, e)
			}
		}
		list = dedup

		if isBitArea(k.area) {
			for _, e := range list {
				if truncated {
					break
				}
				val := 0.0
				valText := "0"
				hexText := "00"
				if e.Raw != 0 {
					val = 1.0
					valText = "1"
					hexText = "01"
				}
				switch q.Kind {
				case QueryAny:
					add(Candidate{
						Slave: e.Slave, Area: e.Area, AreaName: areaName(e.Area),
						Offset: e.Offset, Ref: e.Ref, Type: modbus.TypeBool, Scale: 1,
						Value: val, HasNumeric: true, ValueText: valText, Hex: hexText,
						Zero: e.Raw == 0, Changed: e.Changed, BatchOnly: e.BatchOnly,
					})
				case QueryNumber:
					d := math.Abs(val - q.Target)
					if d <= q.Tolerance {
						add(Candidate{
							Slave: e.Slave, Area: e.Area, AreaName: areaName(e.Area),
							Offset: e.Offset, Ref: e.Ref, Type: modbus.TypeBool, Scale: 1,
							Value: val, HasNumeric: true, ValueText: valText, Hex: hexText,
							Delta: d, Zero: e.Raw == 0, Changed: e.Changed, BatchOnly: e.BatchOnly,
						})
					}
				case QueryBit:
					want := true
					if q.BitValue != nil {
						want = *q.BitValue
					}
					if (e.Raw != 0) == want {
						add(Candidate{
							Slave: e.Slave, Area: e.Area, AreaName: areaName(e.Area),
							Offset: e.Offset, Ref: e.Ref, Type: modbus.TypeBool, Scale: 1,
							Value: val, HasNumeric: true, ValueText: valText, Hex: hexText,
							Zero: e.Raw == 0, Changed: e.Changed, BatchOnly: e.BatchOnly,
						})
					}
				case QueryHex:
					if len(hexNeedle) == 1 && ((e.Raw != 0 && hexNeedle[0] == 1) || (e.Raw == 0 && hexNeedle[0] == 0)) {
						add(Candidate{
							Slave: e.Slave, Area: e.Area, AreaName: areaName(e.Area),
							Offset: e.Offset, Ref: e.Ref, Type: modbus.TypeBool, Scale: 1,
							Value: val, HasNumeric: true, ValueText: valText, Hex: hexText,
							Zero: e.Raw == 0, Changed: e.Changed, BatchOnly: e.BatchOnly,
						})
					}
				}
			}
			continue
		}

		// Split register entries into contiguous offset runs so multi-word decoding never crosses gaps.
		for runStart := 0; runStart < len(list) && !truncated; {
			runEnd := runStart + 1
			for runEnd < len(list) && uint32(list[runEnd].Offset) == uint32(list[runEnd-1].Offset)+1 {
				runEnd++
			}
			run := list[runStart:runEnd]
			runStart = runEnd

			regs := make([]uint16, len(run))
			for i, e := range run {
				regs[i] = e.Raw
			}

			switch q.Kind {
			case QueryAny:
				for i, e := range run {
					if !add(Candidate{
						Slave: e.Slave, Area: e.Area, AreaName: areaName(e.Area),
						Offset: e.Offset, Ref: e.Ref, Type: modbus.TypeUint16, Order: modbus.OrderAB, Scale: 1,
						Value: float64(regs[i]), HasNumeric: true, ValueText: strconv.FormatUint(uint64(regs[i]), 10),
						Hex: fmt.Sprintf("%04X", regs[i]), Zero: regs[i] == 0, Changed: e.Changed, BatchOnly: e.BatchOnly,
					}) {
						break
					}
				}

			case QueryNumber:
				for i := range run {
					if truncated {
						break
					}
					for _, plan := range numericPlans {
						w := plan.width
						if i+w > len(run) {
							continue
						}
						sliceRegs := regs[i : i+w]
						var hexStr string
						var flagsReady, allZero, anyChanged, anyBatch bool
						for _, ord := range plan.orders {
							rawVal, err := modbus.DecodeRaw(plan.dt, ord, sliceRegs)
							if err != nil || math.IsNaN(rawVal) || math.IsInf(rawVal, 0) {
								continue
							}
							for _, sc := range scales {
								scaled := rawVal * sc
								if math.IsNaN(scaled) || math.IsInf(scaled, 0) {
									continue
								}
								delta := math.Abs(scaled - q.Target)
								if delta > q.Tolerance {
									continue
								}
								if !flagsReady {
									allZero, anyChanged, anyBatch = spanFlags(run[i : i+w])
									hexStr = formatRegsHex(sliceRegs)
									flagsReady = true
								}
								valText := formatValueText(plan.dt, ord, sliceRegs, scaled, sc)
								if !add(Candidate{
									Slave: run[i].Slave, Area: run[i].Area, AreaName: areaName(run[i].Area),
									Offset: run[i].Offset, Ref: run[i].Ref, Type: plan.dt, Order: ord, Scale: sc,
									Value: scaled, HasNumeric: true, ValueText: valText, Hex: hexStr,
									Delta: delta, Zero: allZero, Changed: anyChanged, BatchOnly: anyBatch,
								}) {
									break
								}
							}
							if truncated {
								break
							}
						}
					}
				}

			case QueryBit:
				wantNonZero := true
				if q.BitValue != nil {
					wantNonZero = *q.BitValue
				}
				for i, e := range run {
					if (regs[i] != 0) != wantNonZero {
						continue
					}
					if !add(Candidate{
						Slave: e.Slave, Area: e.Area, AreaName: areaName(e.Area),
						Offset: e.Offset, Ref: e.Ref, Type: modbus.TypeUint16, Order: modbus.OrderAB, Scale: 1,
						Value: float64(regs[i]), HasNumeric: true, ValueText: strconv.FormatUint(uint64(regs[i]), 10),
						Hex: fmt.Sprintf("%04X", regs[i]), Zero: regs[i] == 0, Changed: e.Changed, BatchOnly: e.BatchOnly,
					}) {
						break
					}
				}

			case QueryHex:
				wordNeed := (len(hexNeedle) + 1) / 2
				rawBytes := modbus.RegistersToBytes(regs)
				for i := 0; i+wordNeed <= len(run) && !truncated; i++ {
					win := rawBytes[i*2 : i*2+len(hexNeedle)]
					if !slices.Equal(win, hexNeedle) {
						continue
					}
					sliceRegs := regs[i : i+wordNeed]
					allZero, anyChanged, anyBatch := spanFlags(run[i : i+wordNeed])
					add(Candidate{
						Slave: run[i].Slave, Area: run[i].Area, AreaName: areaName(run[i].Area),
						Offset: run[i].Offset, Ref: run[i].Ref, Type: modbus.DataType("HEX"), Order: modbus.OrderAB, Scale: 1,
						ValueText: strings.ToUpper(hex.EncodeToString(win)), Hex: formatRegsHex(sliceRegs),
						Zero: allZero, Changed: anyChanged, BatchOnly: anyBatch,
					})
				}

			case QueryString:
				rawAB := modbus.RegistersToBytes(regs)
				rawBA := swapPairs(rawAB)
				for _, variant := range []struct {
					order modbus.ByteOrder
					data  []byte
				}{
					{modbus.OrderAB, rawAB},
					{modbus.OrderBA, rawBA},
				} {
					if truncated {
						break
					}
					lowerHay := strings.ToLower(string(sanitizePrintable(variant.data)))
					searchFrom := 0
					for searchFrom < len(lowerHay) && !truncated {
						idx := strings.Index(lowerHay[searchFrom:], lowerNeedle)
						if idx < 0 {
							break
						}
						pos := searchFrom + idx
						searchFrom = pos + max(1, len(lowerNeedle))
						wordIdx := pos / 2
						wordEnd := (pos + len(lowerNeedle) + 1) / 2
						if wordIdx >= len(run) {
							break
						}
						if wordEnd > len(run) {
							wordEnd = len(run)
						}
						if wordEnd <= wordIdx {
							wordEnd = wordIdx + 1
						}
						sliceRegs := regs[wordIdx:wordEnd]
						allZero, anyChanged, anyBatch := spanFlags(run[wordIdx:wordEnd])
						matched := decodeStringRegs(sliceRegs, variant.order)
						add(Candidate{
							Slave: run[wordIdx].Slave, Area: run[wordIdx].Area, AreaName: areaName(run[wordIdx].Area),
							Offset: run[wordIdx].Offset, Ref: run[wordIdx].Ref, Type: modbus.DataType("STRING"),
							Order: variant.order, Scale: 1, ValueText: matched, Hex: formatRegsHex(sliceRegs),
							Zero: allZero, Changed: anyChanged, BatchOnly: anyBatch,
						})
					}
				}
			}
		}
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].Delta != out[j].Delta {
			return out[i].Delta < out[j].Delta
		}
		if out[i].Slave != out[j].Slave {
			return out[i].Slave < out[j].Slave
		}
		if out[i].Area != out[j].Area {
			return out[i].Area < out[j].Area
		}
		if out[i].Offset != out[j].Offset {
			return out[i].Offset < out[j].Offset
		}
		if out[i].Type != out[j].Type {
			return out[i].Type < out[j].Type
		}
		return out[i].Order < out[j].Order
	})
	return out, truncated
}

// FilterSnapshot applies zero-packet local filtering (usable, non-zero, zero, changed, error, range, text).
func FilterSnapshot(snap Snapshot, f FilterSpec) FilterView {
	textNeedle := strings.ToLower(strings.TrimSpace(f.Text))
	view := FilterView{
		Filter:     f,
		Entries:    []RegisterEntry{},
		Candidates: []Candidate{},
		Spans:      []AddressSpan{},
	}

	if textNeedle == "" && !f.ErrorsOnly && !f.NonZero && !f.ZeroOnly && !f.ChangedOnly && f.Slave == 0 && f.Area == modbus.AreaNone && f.Min == nil && f.Max == nil {
		view.Entries = make([]RegisterEntry, 0, len(snap.Entries))
	}
	for _, e := range snap.Entries {
		if !matchEntryFilter(e, f, textNeedle) {
			continue
		}
		view.Entries = append(view.Entries, e)
	}

	// Older snapshots can contain a capped raw candidate prefix.
	rawCapped := (snap.Spec.Query.Kind == QueryAny || snap.Spec.Query.Kind == "") && snap.Summary.Truncated
	if !f.ErrorsOnly && !rawCapped {
		for _, c := range snap.Candidates {
			if !matchCandidateFilter(c, f, textNeedle) {
				continue
			}
			view.Candidates = append(view.Candidates, c)
		}
	}

	for _, sp := range snap.Spans {
		if f.Slave != 0 && sp.Slave != f.Slave {
			continue
		}
		if f.Area != modbus.AreaNone && sp.Area != f.Area {
			continue
		}
		switch {
		case f.ErrorsOnly:
			if sp.State == SpanReadable {
				continue
			}
		case f.NonZero:
			if sp.State != SpanReadable || sp.NonZeroCount == 0 {
				continue
			}
		case f.ZeroOnly:
			if sp.State != SpanReadable || sp.ZeroCount == 0 {
				continue
			}
		case f.Usable:
			if sp.State != SpanReadable {
				continue
			}
		}
		if textNeedle != "" && !strings.Contains(strings.ToLower(sp.RefSpan+" "+string(sp.State)+" "+sp.AreaName), textNeedle) {
			continue
		}
		view.Spans = append(view.Spans, sp)
	}

	return view
}

func matchEntryFilter(e RegisterEntry, f FilterSpec, textNeedle string) bool {
	if f.Slave != 0 && e.Slave != f.Slave {
		return false
	}
	if f.Area != modbus.AreaNone && e.Area != f.Area {
		return false
	}
	if f.ErrorsOnly {
		if e.Status == "ok" {
			return false
		}
	} else {
		if (f.Usable || f.NonZero || f.ZeroOnly || f.ChangedOnly) && e.Status != "ok" {
			return false
		}
		if f.NonZero && e.Zero {
			return false
		}
		if f.ZeroOnly && !e.Zero {
			return false
		}
		if f.ChangedOnly && !e.Changed {
			return false
		}
		if f.Min != nil && float64(e.Raw) < *f.Min {
			return false
		}
		if f.Max != nil && float64(e.Raw) > *f.Max {
			return false
		}
	}
	if textNeedle != "" {
		var buf [96]byte
		b := strconv.AppendUint(buf[:0], uint64(e.Slave), 10)
		b = append(b, ' ')
		b = append(b, e.AreaName...)
		b = append(b, ' ')
		b = append(b, e.Ref...)
		b = append(b, ' ')
		b = strconv.AppendUint(b, uint64(e.Raw), 10)
		b = append(b, ' ')
		const digits = "0123456789abcdef"
		b = append(b, digits[e.Raw>>12], digits[(e.Raw>>8)&15], digits[(e.Raw>>4)&15], digits[e.Raw&15], ' ')
		hay := strings.ToLower(string(append(b, e.Error...)))
		if !strings.Contains(hay, textNeedle) {
			return false
		}
	}
	return true
}

func matchCandidateFilter(c Candidate, f FilterSpec, textNeedle string) bool {
	if f.Slave != 0 && c.Slave != f.Slave {
		return false
	}
	if f.Area != modbus.AreaNone && c.Area != f.Area {
		return false
	}
	if f.NonZero && c.Zero {
		return false
	}
	if f.ZeroOnly && !c.Zero {
		return false
	}
	if f.ChangedOnly && !c.Changed {
		return false
	}
	if f.Min != nil && (!c.HasNumeric || c.Value < *f.Min) {
		return false
	}
	if f.Max != nil && (!c.HasNumeric || c.Value > *f.Max) {
		return false
	}
	if textNeedle != "" {
		hay := strings.ToLower(fmt.Sprintf("%d %s %s %s %s %s %s", c.Slave, c.AreaName, c.Ref, c.Type, c.Order, c.ValueText, c.Hex))
		if !strings.Contains(hay, textNeedle) {
			return false
		}
	}
	return true
}

func ordersFor(dt modbus.DataType, requested []modbus.ByteOrder) []modbus.ByteOrder {
	allowed := dt.Orders()
	if len(requested) == 0 {
		return allowed
	}
	var out []modbus.ByteOrder
	for _, o := range requested {
		mapped := o.For(dt)
		if slices.Contains(allowed, mapped) && !slices.Contains(out, mapped) {
			out = append(out, mapped)
		}
	}
	if len(out) == 0 {
		return allowed
	}
	return out
}

func spanFlags(run []RegisterEntry) (allZero, anyChanged, anyBatch bool) {
	allZero = true
	for _, e := range run {
		if !e.Zero {
			allZero = false
		}
		if e.Changed {
			anyChanged = true
		}
		if e.BatchOnly {
			anyBatch = true
		}
	}
	return
}

func formatRegsHex(regs []uint16) string {
	var b strings.Builder
	for i, r := range regs {
		if i > 0 {
			b.WriteByte(' ')
		}
		fmt.Fprintf(&b, "%04X", r)
	}
	return b.String()
}

func formatValueText(dt modbus.DataType, ord modbus.ByteOrder, regs []uint16, scaled, scale float64) string {
	if scale == 1 && !dt.Float() {
		if exact, err := modbus.FormatInt(dt, ord, regs); err == nil {
			return exact
		}
	}
	return strconv.FormatFloat(scaled, 'g', -1, 64)
}

func swapPairs(in []byte) []byte {
	out := make([]byte, len(in))
	copy(out, in)
	for i := 0; i+1 < len(out); i += 2 {
		out[i], out[i+1] = out[i+1], out[i]
	}
	return out
}

func decodeStringRegs(regs []uint16, order modbus.ByteOrder) string {
	raw := modbus.RegistersToBytes(regs)
	if order == modbus.OrderBA {
		raw = swapPairs(raw)
	}
	clean := sanitizePrintable(raw)
	s := strings.Trim(string(clean), "\x00")
	if strings.ContainsRune(s, '\x00') {
		s = strings.ReplaceAll(s, "\x00", " ")
	}
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "?")
	}
	return s
}

func sanitizePrintable(in []byte) []byte {
	out := make([]byte, len(in))
	for i, b := range in {
		if b >= 0x20 && b <= 0x7e {
			out[i] = b
		} else {
			out[i] = 0x00
		}
	}
	return out
}
