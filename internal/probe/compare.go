package probe

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"sort"
)

// ComparisonKey identifies the same request in two exported detection runs.
// Phase and quantity are retained: a batch success does not prove a single
// address is readable, and timings for different request sizes are not equal.
type ComparisonKey struct {
	Slave, Function   byte
	Address, Quantity uint16
	Phase             string
}

type ComparisonRow struct {
	Key           ComparisonKey
	Before, After *JSONLEntry
}

// ReadJSONL reads the request detail exported alongside a detection report.
func ReadJSONL(r io.Reader) ([]JSONLEntry, error) {
	s := bufio.NewScanner(r)
	s.Buffer(make([]byte, 0, 64<<10), 16<<20)
	var out []JSONLEntry
	for s.Scan() {
		var e JSONLEntry
		if err := json.Unmarshal(s.Bytes(), &e); err != nil {
			return nil, fmt.Errorf("JSONL 第 %d 行：%w", len(out)+1, err)
		}
		if e.Quantity == 0 || e.Result == "" {
			return nil, fmt.Errorf("JSONL 第 %d 行缺少请求数量或结果", len(out)+1)
		}
		out = append(out, e)
	}
	if err := s.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("JSONL 没有请求记录")
	}
	return out, nil
}

// CompareRequests pairs the last observation for each identical request.
// Unmatched entries remain nil, meaning not observed rather than failed.
func CompareRequests(before, after []JSONLEntry) []ComparisonRow {
	m := map[ComparisonKey]*ComparisonRow{}
	add := func(entries []JSONLEntry, first bool) {
		for _, e := range entries {
			k := ComparisonKey{e.Slave, e.Function, e.Address, e.Quantity, e.Phase}
			row := m[k]
			if row == nil {
				row = &ComparisonRow{Key: k}
				m[k] = row
			}
			v := e
			if first {
				row.Before = &v
			} else {
				row.After = &v
			}
		}
	}
	add(before, true)
	add(after, false)
	out := make([]ComparisonRow, 0, len(m))
	for _, r := range m {
		out = append(out, *r)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i].Key, out[j].Key
		if a.Slave != b.Slave {
			return a.Slave < b.Slave
		}
		if a.Function != b.Function {
			return a.Function < b.Function
		}
		if a.Address != b.Address {
			return a.Address < b.Address
		}
		if a.Quantity != b.Quantity {
			return a.Quantity < b.Quantity
		}
		return a.Phase < b.Phase
	})
	return out
}
