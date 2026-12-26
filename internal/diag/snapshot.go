package diag

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"math"
	"math/big"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	SnapshotSourceManual      = "manual"
	SnapshotSourceBeforeWrite = "auto_before_write"
	SnapshotSourceOnFault     = "auto_on_fault"

	defaultMaxSnapshots = 20
)

// SnapshotItem stores an immutable point reading captured inside a PointSnapshot.
type SnapshotItem struct {
	Key          PointKey
	DataType     string
	Endian       string
	Scale        float64
	Unit         string
	RawRegs      []uint16
	HexText      string
	ScaledText   string
	NumericValue float64
	HasNumeric   bool
	Quality      string // "" or "ok" means healthy
	PacketID     int64
}

func cloneSnapshotItem(in SnapshotItem) SnapshotItem {
	out := in
	out.Key = normalizePointKey(in.Key)
	out.RawRegs = slices.Clone(in.RawRegs)
	if strings.TrimSpace(out.HexText) == "" && len(out.RawRegs) > 0 {
		out.HexText = formatRegsHex(out.RawRegs)
	}
	if strings.TrimSpace(out.Quality) == "" {
		out.Quality = "ok"
	}
	return out
}

func formatRegsHex(regs []uint16) string {
	parts := make([]string, len(regs))
	for i, r := range regs {
		parts[i] = fmt.Sprintf("0x%04X", r)
	}
	return strings.Join(parts, " ")
}

// PointSnapshot is an immutable point-in-time capture of workspace registers.
type PointSnapshot struct {
	ID        string
	Label     string
	CreatedAt time.Time
	Source    string
	Pinned    bool
	Items     map[PointKey]SnapshotItem
}

func cloneSnapshot(in PointSnapshot) PointSnapshot {
	out := in
	out.Items = make(map[PointKey]SnapshotItem, len(in.Items))
	for k, v := range in.Items {
		out.Items[k] = cloneSnapshotItem(v)
	}
	return out
}

// DiffStatus classifies the comparison result of a single point between two snapshots.
type DiffStatus string

const (
	DiffUnchanged DiffStatus = "unchanged"
	DiffModified  DiffStatus = "modified"
	DiffAdded     DiffStatus = "added"
	DiffRemoved   DiffStatus = "removed"
	DiffFaulted   DiffStatus = "faulted"
)

// DiffOptions controls filtering and value formatting during snapshot comparison.
type DiffOptions struct {
	OnlyChanged bool
	CompareHex  bool
}

// SnapshotDiffRow represents one row in the snapshot diff table.
type SnapshotDiffRow struct {
	Key       PointKey
	Status    DiffStatus
	Left      *SnapshotItem
	Right     *SnapshotItem
	DeltaText string
}

// SnapshotStore retains a bounded list of point snapshots with baseline pinning.
type SnapshotStore struct {
	mu           sync.RWMutex
	maxSnapshots int
	seq          int64
	baselineID   string
	order        []string // oldest -> newest
	snapshots    map[string]PointSnapshot
}

// NewSnapshotStore creates a thread-safe bounded SnapshotStore (default capacity 20).
func NewSnapshotStore(maxSnapshots int) *SnapshotStore {
	if maxSnapshots <= 0 {
		maxSnapshots = defaultMaxSnapshots
	}
	return &SnapshotStore{
		maxSnapshots: maxSnapshots,
		snapshots:    make(map[string]PointSnapshot),
	}
}

// Capture records a new immutable snapshot and evicts the oldest unpinned snapshot if over capacity.
func (s *SnapshotStore) Capture(label, source string, items []SnapshotItem, now time.Time) PointSnapshot {
	if now.IsZero() {
		now = time.Now()
	}
	if strings.TrimSpace(source) == "" {
		source = SnapshotSourceManual
	}
	if strings.TrimSpace(label) == "" {
		label = now.Format("2006-01-02 15:04:05")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.seq++
	id := fmt.Sprintf("snap-%d", s.seq)
	snap := PointSnapshot{
		ID:        id,
		Label:     strings.TrimSpace(label),
		CreatedAt: now,
		Source:    source,
		Items:     make(map[PointKey]SnapshotItem, len(items)),
	}
	for _, item := range items {
		norm := cloneSnapshotItem(item)
		snap.Items[norm.Key] = norm
	}

	s.snapshots[id] = snap
	s.order = append(s.order, id)
	s.evictIfNeededLocked()
	return cloneSnapshot(snap)
}

func (s *SnapshotStore) evictIfNeededLocked() {
	for len(s.order) > s.maxSnapshots {
		evictIdx := -1
		for i, id := range s.order {
			if id == s.baselineID || s.snapshots[id].Pinned {
				continue
			}
			evictIdx = i
			break
		}
		if evictIdx < 0 {
			// All snapshots are pinned; stop evicting to honor explicit pins.
			break
		}
		evictID := s.order[evictIdx]
		delete(s.snapshots, evictID)
		s.order = append(s.order[:evictIdx], s.order[evictIdx+1:]...)
	}
}

// SetBaseline marks an existing snapshot as the active baseline.
// Eviction already protects s.baselineID without permanently pinning superseded baselines.
func (s *SnapshotStore) SetBaseline(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.snapshots[id]; !ok {
		return fmt.Errorf("未找到快照: %s", id)
	}
	s.baselineID = id
	s.evictIfNeededLocked()
	return nil
}

// Baseline returns the currently selected baseline snapshot, if any.
func (s *SnapshotStore) Baseline() (PointSnapshot, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if s.baselineID == "" {
		return PointSnapshot{}, false
	}
	snap, ok := s.snapshots[s.baselineID]
	if !ok {
		return PointSnapshot{}, false
	}
	return cloneSnapshot(snap), true
}

// SetPinned toggles eviction protection for a snapshot.
func (s *SnapshotStore) SetPinned(id string, pinned bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	snap, ok := s.snapshots[id]
	if !ok {
		return fmt.Errorf("未找到快照: %s", id)
	}
	snap.Pinned = pinned
	s.snapshots[id] = snap
	if !pinned {
		s.evictIfNeededLocked()
	}
	return nil
}

// Get retrieves a copy of a snapshot by ID.
func (s *SnapshotStore) Get(id string) (PointSnapshot, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	snap, ok := s.snapshots[id]
	if !ok {
		return PointSnapshot{}, false
	}
	return cloneSnapshot(snap), true
}

// List returns all retained snapshots in newest-first order.
func (s *SnapshotStore) List() []PointSnapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]PointSnapshot, 0, len(s.order))
	for i := len(s.order) - 1; i >= 0; i-- {
		if snap, ok := s.snapshots[s.order[i]]; ok {
			out = append(out, cloneSnapshot(snap))
		}
	}
	return out
}

// Delete removes a snapshot by ID. If it was the baseline, baseline is cleared.
func (s *SnapshotStore) Delete(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.snapshots[id]; !ok {
		return false
	}
	delete(s.snapshots, id)
	if s.baselineID == id {
		s.baselineID = ""
	}
	for i, cur := range s.order {
		if cur == id {
			s.order = append(s.order[:i], s.order[i+1:]...)
			break
		}
	}
	return true
}

// DiffSnapshots compares left (baseline) against right (target/live) and returns
// deterministically sorted diff rows.
func DiffSnapshots(left, right PointSnapshot, opts DiffOptions) []SnapshotDiffRow {
	// Filter before sorting or copying values. Faults and recoveries must
	// remain visible even when the register bytes are unchanged.
	var keys []PointKey
	if !opts.OnlyChanged {
		keys = make([]PointKey, 0, max(len(left.Items), len(right.Items)))
	}
	for k, before := range left.Items {
		if opts.OnlyChanged {
			if after, ok := right.Items[k]; ok && isQualityOK(after.Quality) && !isSnapshotItemModified(before, after, opts.CompareHex) {
				continue
			}
		}
		keys = append(keys, k)
	}
	for k := range right.Items {
		if _, exists := left.Items[k]; !exists {
			keys = append(keys, k)
		}
	}
	sort.Slice(keys, func(i, j int) bool {
		return comparePointKeys(keys[i], keys[j]) < 0
	})

	rows := make([]SnapshotDiffRow, 0, len(keys))
	for _, k := range keys {
		lItem, hasL := left.Items[k]
		rItem, hasR := right.Items[k]

		var row SnapshotDiffRow
		row.Key = k

		switch {
		case !hasL && hasR:
			rc := cloneSnapshotItem(rItem)
			row.Right = &rc
			if !isQualityOK(rc.Quality) {
				row.Status = DiffFaulted
				row.DeltaText = "新增且异常: " + rc.Quality
			} else {
				row.Status = DiffAdded
				row.DeltaText = "新增点位"
			}

		case hasL && !hasR:
			lc := cloneSnapshotItem(lItem)
			row.Left = &lc
			row.Status = DiffRemoved
			row.DeltaText = "已移除"

		default:
			lc := cloneSnapshotItem(lItem)
			rc := cloneSnapshotItem(rItem)
			row.Left = &lc
			row.Right = &rc

			if !isQualityOK(rc.Quality) {
				row.Status = DiffFaulted
				row.DeltaText = "质量异常: " + rc.Quality
			} else if isSnapshotItemModified(lc, rc, opts.CompareHex) {
				row.Status = DiffModified
				row.DeltaText = formatDiffDelta(lc, rc, opts.CompareHex)
			} else {
				row.Status = DiffUnchanged
				row.DeltaText = "-"
			}
		}

		rows = append(rows, row)
	}
	return rows
}

func isSnapshotItemModified(left, right SnapshotItem, compareHex bool) bool {
	if !isQualityOK(left.Quality) && isQualityOK(right.Quality) {
		return true
	}
	if compareHex {
		if len(left.RawRegs) > 0 || len(right.RawRegs) > 0 {
			return !slices.Equal(left.RawRegs, right.RawRegs)
		}
		return left.HexText != right.HexText
	}
	if left.Unit != right.Unit || left.DataType != right.DataType || left.Scale != right.Scale || left.Endian != right.Endian {
		return true
	}
	if left.HasNumeric && right.HasNumeric {
		if left.NumericValue == right.NumericValue && left.ScaledText != right.ScaledText {
			if d := integerDelta(left, right); d != nil {
				return d.Sign() != 0
			}
		}
		return left.NumericValue != right.NumericValue
	}
	if left.ScaledText != right.ScaledText {
		return true
	}
	return !slices.Equal(left.RawRegs, right.RawRegs)
}

// ScaledText preserves integer bits that float64 cannot represent.
func integerDelta(a, b SnapshotItem) *big.Int {
	if len(a.ScaledText) > 21 || len(b.ScaledText) > 21 {
		return nil
	}
	x, ok := new(big.Int).SetString(a.ScaledText, 10)
	y, valid := new(big.Int).SetString(b.ScaledText, 10)
	if !ok || !valid {
		return nil
	}
	return y.Sub(y, x)
}

func formatDiffDelta(left, right SnapshotItem, compareHex bool) string {
	if compareHex {
		return fmt.Sprintf("%s -> %s", left.HexText, right.HexText)
	}
	if !isQualityOK(left.Quality) && isQualityOK(right.Quality) {
		return "质量恢复"
	}
	if left.Unit != right.Unit || left.DataType != right.DataType || left.Scale != right.Scale || left.Endian != right.Endian {
		return "点位定义变化"
	}
	if left.HasNumeric && right.HasNumeric {
		diff := right.NumericValue - left.NumericValue
		sign := "+"
		if diff < 0 {
			sign = ""
		}
		numStr := strconv.FormatFloat(diff, 'f', -1, 64)
		if d := integerDelta(left, right); d != nil {
			sign, numStr = "+", d.String()
			if d.Sign() < 0 {
				sign = ""
			}
		}
		unit := strings.TrimSpace(right.Unit)
		if unit == "" {
			unit = strings.TrimSpace(left.Unit)
		}
		if unit != "" {
			return fmt.Sprintf("%s%s %s", sign, numStr, unit)
		}
		return sign + numStr
	}
	return fmt.Sprintf("%s -> %s", left.ScaledText, right.ScaledText)
}

// FormatSnapshotDiffCSV encodes diff rows into a UTF-8 BOM CSV byte slice for Excel compatibility.
func FormatSnapshotDiffCSV(rows []SnapshotDiffRow, useHex bool) ([]byte, error) {
	var buf bytes.Buffer
	buf.Write([]byte{0xEF, 0xBB, 0xBF})

	w := csv.NewWriter(&buf)
	header := []string{"站号", "寄存器区", "偏移", "点位名称", "状态", "基准值", "对比值", "变化量", "基准质量", "对比质量", "关联报文ID"}
	if err := w.Write(header); err != nil {
		return nil, err
	}

	for _, r := range rows {
		var leftVal, rightVal, leftQual, rightQual, pktID string
		if r.Left != nil {
			if useHex {
				leftVal = r.Left.HexText
			} else {
				leftVal = r.Left.ScaledText
			}
			leftQual = r.Left.Quality
		}
		if r.Right != nil {
			if useHex {
				rightVal = r.Right.HexText
			} else {
				rightVal = r.Right.ScaledText
			}
			rightQual = r.Right.Quality
			if r.Right.PacketID > 0 {
				pktID = strconv.FormatInt(r.Right.PacketID, 10)
			}
		}

		record := []string{
			strconv.Itoa(int(r.Key.SlaveID)),
			r.Key.Area,
			strconv.Itoa(int(r.Key.Offset)),
			r.Key.Name,
			string(r.Status),
			leftVal,
			rightVal,
			r.DeltaText,
			leftQual,
			rightQual,
			pktID,
		}
		for i, field := range record {
			if len(field) > 0 && (field[0] == '\t' || field[0] == '\r') {
				record[i] = "'" + field
				continue
			}
			if t := strings.TrimSpace(field); t != "" && strings.ContainsAny(t[:1], "=+-@") {
				if v, err := strconv.ParseFloat(t, 64); err != nil || math.IsInf(v, 0) || math.IsNaN(v) {
					record[i] = "'" + field
				}
			}
		}
		if err := w.Write(record); err != nil {
			return nil, err
		}
	}

	w.Flush()
	if err := w.Error(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
