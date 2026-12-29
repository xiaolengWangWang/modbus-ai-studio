package regsearch

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"modbus-ai-studio/internal/modbus"
)

// A raw scan has one result per readable address. Above the decode limit,
// use Entries directly instead of building a partial duplicate of the table.
func scanCandidates(entries []RegisterEntry, q Query, limit int) ([]Candidate, bool) {
	if limit <= 0 {
		limit = DefaultMaxCandidates
	}
	if (q.Kind == QueryAny || q.Kind == "") && len(entries) > limit {
		return []Candidate{}, true
	}
	return MatchEntries(entries, q, limit)
}

// Read only contiguous runs of known points. A newly invalid address splits
// its batch recursively, without converting both healthy sides to single reads.
func refineRaw(ctx context.Context, c Client, prev Snapshot, view FilterView, spec RefineSpec, progress func(Progress)) (Snapshot, error) {
	out := Snapshot{Version: SnapshotVersion, CreatedAt: time.Now().UTC(), Spec: prev.Spec, SlaveHits: slices.Clone(prev.SlaveHits), Entries: []RegisterEntry{}, Spans: []AddressSpan{}, Summary: Summary{Strategy: prev.Spec.Strategy}}
	SortFilterView(&view, "addr", false)
	entries := view.Entries
	timeout := spec.Timeout
	if timeout == 0 {
		timeout = prev.Spec.Timeout
	}
	var read func([]RegisterEntry) error
	read = func(batch []RegisterEntry) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		first := batch[0]
		resp, err := readOnce(ctx, c, first.Slave, first.Area, first.Offset, uint16(len(batch)), timeout, prev.Spec.RequestDelay, &out.Summary.Requests)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			ex, ok := modbus.AsException(err)
			if !ok || (ex.Code != modbus.ExceptionIllegalDataAddress && ex.Code != modbus.ExceptionIllegalDataValue) {
				return err
			}
			if len(batch) == 1 {
				appendSpan(&out, first.Slave, first.Area, uint32(first.Offset), uint32(first.Offset)+1, SpanError, byte(ex.Code), 0, 0)
				return nil
			}
			mid := len(batch) / 2
			if err := read(batch[:mid]); err != nil {
				return err
			}
			return read(batch[mid:])
		}
		bits := isBitArea(first.Area)
		if resp == nil || (bits && len(resp.Bits) < len(batch)) || (!bits && len(resp.Registers) < len(batch)) {
			return errors.New("寻点响应长度不足，已保留原快照")
		}
		for i, old := range batch {
			raw := extractSingle(first.Area, resp, i)
			mask := old.ToggleMask
			switch spec.Delta {
			case DeltaInitial:
				initial := old.Raw
				if old.InitialRaw != nil {
					initial = *old.InitialRaw
				}
				if raw != initial {
					continue
				}
			case DeltaToggle:
				changed := raw ^ old.Raw
				if mask != 0 {
					changed &= mask
				}
				if changed == 0 {
					continue
				}
				mask = changed
			default:
				if !matchDelta(float64(old.Raw), float64(raw), "", "", true, spec) {
					continue
				}
			}
			e := old
			before := old.Raw
			e.PrevRaw = &before
			if e.InitialRaw == nil {
				e.InitialRaw = e.PrevRaw
			}
			e.Raw, e.Changed, e.Zero, e.ToggleMask, e.BatchOnly = raw, raw != before, raw == 0, mask, len(batch) > 1
			out.Entries = append(out.Entries, e)
			if e.Zero {
				out.Summary.ZeroEntries++
			} else {
				out.Summary.NonZeroEntries++
			}
		}
		return nil
	}
	var lastSlave byte
	var lastProgress time.Time
	for i := 0; i < len(entries); {
		first := entries[i]
		if first.Status != "ok" || first.Slave == 0 || !isValidArea(first.Area) {
			i++
			continue
		}
		if first.Slave != lastSlave {
			out.Summary.SlavesScanned++
			lastSlave = first.Slave
		}
		chunk := prev.Spec.ChunkRegs
		if chunk <= 0 || chunk > MaxChunkRegs {
			chunk = DefaultChunkRegs
		}
		if isBitArea(first.Area) {
			chunk = DefaultChunkBits
		}
		j := i + 1
		for j < len(entries) && j-i < chunk {
			e := entries[j]
			if e.Slave != first.Slave || e.Area != first.Area || int(e.Offset) != int(first.Offset)+j-i || e.Status != "ok" {
				break
			}
			j++
		}
		if err := read(entries[i:j]); err != nil {
			if ctx.Err() != nil {
				out.Summary.Canceled = true
				return out, nil
			}
			return out, err
		}
		i = j
		if progress != nil && (i == len(entries) || time.Since(lastProgress) >= 100*time.Millisecond) {
			lastProgress = time.Now()
			progress(Progress{Stage: "refine", Slave: first.Slave, Area: first.Area, Offset: uint32(entries[j-1].Offset) + 1, DoneUnits: i, TotalUnits: len(entries), Hits: len(out.Entries), NonZero: out.Summary.NonZeroEntries, Requests: out.Summary.Requests})
		}
	}
	// Form spans once per surviving run rather than formatting one span per point.
	for i := 0; i < len(out.Entries); {
		e := out.Entries[i]
		j, n := i, 0
		for j < len(out.Entries) {
			x := out.Entries[j]
			if x.Slave != e.Slave || x.Area != e.Area || int(x.Offset) != int(e.Offset)+j-i {
				break
			}
			if !x.Zero {
				n++
			}
			j++
		}
		appendSpan(&out, e.Slave, e.Area, uint32(e.Offset), uint32(e.Offset)+uint32(j-i), SpanReadable, 0, n, j-i-n)
		i = j
	}
	out.Candidates, out.Summary.Truncated = scanCandidates(out.Entries, prev.Spec.Query, prev.Spec.MaxCandidates)
	for i := range out.Candidates {
		c := &out.Candidates[i]
		e := out.Entries[i]
		if c.Slave == e.Slave && c.Area == e.Area && c.Offset == e.Offset {
			c.ToggleMask = e.ToggleMask
			c.PrevValueText = fmt.Sprint(*e.PrevRaw)
		}
	}
	out.Summary.Candidates = len(out.Candidates)
	out.Summary.ReadableEntries = len(out.Entries)
	out.Summary.ErrorSpans = countErrorSpans(out.Spans)
	out.Cursor = &Cursor{Complete: true}
	return out, nil
}
