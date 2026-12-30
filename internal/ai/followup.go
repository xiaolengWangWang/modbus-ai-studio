package ai

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
)

// Only unambiguous requests may bypass a model turn. The device executor still
// enforces the original scope, read budget, cancellation and connection identity.
var (
	rangeRE     = regexp.MustCompile(`偏移\s*([0-9]+)\s*(?:到|至|[-~～–])\s*([0-9]+)`)
	targetRE    = regexp.MustCompile(`(?:现场值|目标值|仪表值)\s*[为是:=：]?\s*([-+]?\d+(?:\.\d+)?)(?:$|[，,。；;\s])`)
	toleranceRE = regexp.MustCompile(`容差\s*[为是:=：]?\s*([0-9]+(?:\.\d+)?)(?:$|[，,。；;\s])`)
)

func followUp(s Snapshot, q string) (ToolCall, bool) {
	var none ToolCall
	if len(s.Evidence) < 2 || strings.ContainsAny(q, "不勿禁别停否") || strings.Contains(q, "仅") || strings.Contains(q, "只需") {
		return none, false
	}
	var auth struct {
		Scope struct {
			From   int  `json:"from_slave"`
			To     int  `json:"to_slave"`
			Start  int  `json:"first_offset"`
			End    int  `json:"last_offset"`
			Values bool `json:"allow_values"`
		} `json:"scope"`
	}
	first, last := s.Evidence[0], s.Evidence[len(s.Evidence)-1]
	if first.Kind != "debug_scope" || last.Kind != "diagnostic_tool" || json.Unmarshal(first.Data, &auth) != nil {
		return none, false
	}
	scope := auth.Scope
	var prev struct {
		Request ToolCall
		Result  struct {
			Incomplete bool
			Remaining  int   `json:"remaining_requests"`
			Confirmed  []int `json:"confirmed_offsets"`
			Answered   []struct {
				Slave  int
				Normal bool
			}
			Readable int
		}
	}
	if json.Unmarshal(last.Data, &prev) != nil || prev.Result.Incomplete {
		return none, false
	}
	a, r := prev.Request, prev.Result
	if !a.Valid() {
		return none, false
	}
	var next ToolCall
	switch a.Tool {
	case "locate":
		if len(r.Confirmed) != 1 || !strings.Contains(q, "邻") {
			return none, false
		}
		off := r.Confirmed[0]
		if off < *a.Offset || off >= *a.Offset+a.Count {
			return none, false
		}
		start, end := max(scope.Start, off-1), min(scope.End, off+1)
		next = ToolCall{Tool: "verify", Slave: a.Slave, Offset: &start, Count: end - start + 1}
	case "stations", "search":
		if !scope.Values {
			return none, false
		}
		targets, tols := targetRE.FindAllStringSubmatch(q, -1), toleranceRE.FindAllStringSubmatch(q, -1)
		if len(targets) != 1 || len(tols) != 1 {
			return none, false
		}
		target, e1 := strconv.ParseFloat(targets[0][1], 64)
		tol, e2 := strconv.ParseFloat(tols[0][1], 64)
		if e1 != nil || e2 != nil {
			return none, false
		}
		if a.Tool == "stations" {
			spans := rangeRE.FindAllStringSubmatch(q, -1)
			if len(spans) != 1 || len(r.Answered) != 1 || !r.Answered[0].Normal {
				return none, false
			}
			start, e1 := strconv.Atoi(spans[0][1])
			end, e2 := strconv.Atoi(spans[0][2])
			if e1 != nil || e2 != nil || end < start || start < scope.Start || end > scope.End || end > 65535 || r.Remaining < 2 {
				return none, false
			}
			next = ToolCall{Tool: "search", Slave: r.Answered[0].Slave, Offset: &start, Count: end - start + 1}
		} else {
			if r.Readable == 0 || r.Remaining < 1 {
				return none, false
			}
			next = ToolCall{Tool: "find", Slave: a.Slave, Target: &target, Tolerance: tol}
		}
	default:
		return none, false
	}
	if !next.Valid() || next.Slave < scope.From || next.Slave > scope.To || next.Count > r.Remaining {
		return none, false
	}
	if next.Offset != nil && (*next.Offset < scope.Start || *next.Offset+next.Count-1 > scope.End) {
		return none, false
	}
	return next, true
}
