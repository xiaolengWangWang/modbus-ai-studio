package diag

import (
	"math"
	"slices"
	"strings"
	"time"

	"modbus-ai-studio/internal/modbus"
	"modbus-ai-studio/internal/points"
)

// LinkEvent stores only the fields needed to replay health statistics.
// Keep individual RTTs so combining CLI snapshots never averages percentiles.
type LinkEvent struct {
	Slave, FC byte
	Outcome   LinkOutcome
	RTT       time.Duration
	Code      byte
}

func (e LinkEvent) Apply(l *LinkProfiler) {
	l.Observe(e.Slave, e.FC, e.Outcome, e.RTT, e.Code)
}

func (l *LinkProfiler) ObservePacket(p modbus.Packet) {
	if event, ok := PacketEvent(p); ok {
		event.Apply(l)
	}
}

// PacketEvent counts terminal attempts and independent frame diagnostics.
func PacketEvent(p modbus.Packet) (LinkEvent, bool) {
	var outcome LinkOutcome
	var code byte
	switch {
	case p.Dir == modbus.DirTX && p.Status == modbus.StatusConnectionError:
		outcome = LinkDisconnected
	case p.Dir != modbus.DirRX:
		return LinkEvent{}, false
	case p.Status == modbus.StatusLate:
		outcome = LinkLate
	case p.Status == modbus.StatusUnexpected:
		outcome = LinkUnexpected
	case p.RequestID == 0:
		return LinkEvent{}, false
	default:
		switch p.Status {
		case modbus.StatusSuccess:
			outcome = LinkOK
		case modbus.StatusTimeout:
			outcome = LinkTimeout
		case modbus.StatusCRCError:
			outcome = LinkChecksum
		case modbus.StatusException:
			outcome = LinkException
			if ex, ok := modbus.AsException(p.Err); ok && ex != nil {
				code = byte(ex.Code)
			}
		case modbus.StatusConnectionError:
			outcome = LinkDisconnected
		case modbus.StatusNonstandard:
			outcome = LinkNonstandard
		default:
			return LinkEvent{}, false
		}
	}
	return LinkEvent{Slave: p.Slave, FC: byte(p.Function), Outcome: outcome, RTT: p.RTT, Code: code}, true
}

// CachedPoint decodes a single point from a read that has already completed.
// FC01/02 use one 0/1 word per address. Preserve exact text for 64-bit values.
func CachedPoint(window string, slave byte, p points.Point, regs []uint16, at time.Time, scan time.Duration, fault string) ChecklistSample {
	s := ChecklistSample{Window: window, LastOK: at, Scan: scan, Enum: p.Enum}
	s.Low, s.High, s.HasLimits = p.Limits()
	v := &s.Point
	v.Key = PointKey{SlaveID: slave, Area: p.Area.Prefix(), Offset: p.Offset, Name: strings.TrimSpace(p.Ref() + " " + p.Name)}
	v.DataType, v.Endian, v.Scale, v.Unit = string(p.Type), string(p.Order), p.Scale, p.Unit
	v.Quality = fault
	if fault != "" || at.IsZero() {
		return s
	}
	if len(regs) != p.Regs() || len(regs) == 0 {
		v.Quality = "采样长度与点位不符"
		return s
	}
	v.RawRegs = slices.Clone(regs)
	text, _, err := p.Text(regs)
	if err != nil {
		v.Quality = err.Error()
		return s
	}
	v.ScaledText, v.Quality = text, "ok"
	if p.Type != points.TypeString {
		n, _, err := p.Value(regs)
		if err != nil {
			v.Quality = err.Error()
		} else if math.IsNaN(n) || math.IsInf(n, 0) {
			v.Quality = "数值无效"
		} else {
			v.NumericValue, v.HasNumeric = n, true
		}
	}
	return s
}

// Never treat repeated views of the same cached sample as a dead value.
func MarkUnchanged(next, prev []ChecklistSample) {
	type key struct {
		window string
		point  PointKey
	}
	last := make(map[key]ChecklistSample, len(prev))
	for _, s := range prev {
		last[key{s.Window, s.Point.Key}] = s
	}
	for i, s := range next {
		old, ok := last[key{s.Window, s.Point.Key}]
		next[i].Unchanged = false
		if !ok || old.Point.Quality != "ok" || s.Point.Quality != "ok" || old.LastOK.IsZero() || !s.LastOK.After(old.LastOK) || old.Point.DataType != s.Point.DataType ||
			old.Point.Endian != s.Point.Endian || old.Point.Scale != s.Point.Scale {
			continue
		}
		// A register bit shares its raw word with unrelated signals.
		if s.Point.DataType == string(modbus.TypeBool) && old.Point.HasNumeric && s.Point.HasNumeric {
			next[i].Unchanged = old.Point.NumericValue == s.Point.NumericValue
			continue
		}
		next[i].Unchanged = old.Point.ScaledText == s.Point.ScaledText && len(s.Point.RawRegs) > 0 && slices.Equal(old.Point.RawRegs, s.Point.RawRegs)
	}
}
