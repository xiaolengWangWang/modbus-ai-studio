// Package regsearch implements read-only two-stage Modbus discovery:
// Stage 1 finds responding Slave IDs via internal/slavescan; Stage 2 scans
// segmented or full (0–65535) register/coil address spaces, matches values or
// features offline, supports Refine narrowing, and filters snapshots locally
// without sending additional bus traffic.
package regsearch

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"modbus-ai-studio/internal/modbus"
	"modbus-ai-studio/internal/slavescan"
)

const (
	SnapshotVersion               = 1
	MaxSnapshotBytes              = 64 << 20
	DefaultChunkRegs              = 120
	MaxChunkRegs                  = 125
	DefaultChunkBits              = 2000
	MaxRequestDelay               = 5 * time.Second
	DefaultMaxConsecutiveTimeouts = 5
	DefaultMaxCandidates          = 5000
	DefaultSegmentedCount         = 2000
)

// Client sends a single read-only Modbus request. Satisfied by *modbus.Client and fakes.
type Client interface {
	Do(ctx context.Context, req modbus.Request) (*modbus.Response, error)
}

type RangeMode string

const (
	ModeSegmented RangeMode = "segmented"
	ModeFull      RangeMode = "full"
)

type FullStrategy string

const (
	StrategyExact FullStrategy = "exact"
	StrategyFast  FullStrategy = "fast"
)

type QueryKind string

const (
	QueryAny    QueryKind = "any"
	QueryNumber QueryKind = "number"
	QueryHex    QueryKind = "hex"
	QueryString QueryKind = "string"
	QueryBit    QueryKind = "bit"
)

type RefineDelta string

const (
	DeltaInitial   RefineDelta = "initial"
	DeltaToggle    RefineDelta = "toggle"
	DeltaAny       RefineDelta = "any"
	DeltaEq        RefineDelta = "eq"
	DeltaChanged   RefineDelta = "changed"
	DeltaUnchanged RefineDelta = "unchanged"
	DeltaInc       RefineDelta = "inc"
	DeltaDec       RefineDelta = "dec"
)

type SpanState string

const (
	SpanReadable    SpanState = "readable"
	SpanSampled     SpanState = "sampled"
	SpanIllegal     SpanState = "illegal_02"
	SpanUnsupported SpanState = "unsupported_01"
	SpanTimeout     SpanState = "timeout"
	SpanError       SpanState = "error"
)

// AddrRange describes a contiguous protocol offset range [Start, Start+Count).
// Area is optional; AreaNone applies the range to every configured SearchSpec.Areas.
type AddrRange struct {
	Area  modbus.Area `json:"area,omitempty"`
	Start uint16      `json:"start"`
	Count int         `json:"count"`
}

func (r AddrRange) Validate() error {
	if r.Count < 1 || int(r.Start)+r.Count > 65536 {
		return fmt.Errorf("地址范围无效（起始 %d，数量 %d，超出 0–65535）", r.Start, r.Count)
	}
	if r.Area != modbus.AreaNone && !isValidArea(r.Area) {
		return fmt.Errorf("不支持的数据区 %d", r.Area)
	}
	return nil
}

// ParseRanges parses comma-separated ranges such as:
// "40001:200, 41001:100", "0-1999", "40001-40200", or "0x0000:120".
func ParseRanges(spec string) ([]AddrRange, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return nil, errors.New("地址范围不能为空")
	}
	parts := strings.Split(spec, ",")
	out := make([]AddrRange, 0, len(parts))
	for _, raw := range parts {
		token := strings.TrimSpace(raw)
		if token == "" {
			continue
		}
		var ar AddrRange
		if left, right, ok := strings.Cut(token, ":"); ok {
			cands, err := modbus.ParseAddress(strings.TrimSpace(left))
			if err != nil {
				return nil, fmt.Errorf("范围 %q：%w", token, err)
			}
			cnt, err := strconv.Atoi(strings.TrimSpace(right))
			if err != nil || cnt < 1 {
				return nil, fmt.Errorf("范围 %q：数量应为正整数", token)
			}
			ar = AddrRange{Area: cands[0].Area, Start: cands[0].Offset, Count: cnt}
		} else if left, right, ok := strings.Cut(token, "-"); ok {
			c1, err := modbus.ParseAddress(strings.TrimSpace(left))
			if err != nil {
				return nil, fmt.Errorf("范围 %q 起始地址：%w", token, err)
			}
			c2, err := modbus.ParseAddress(strings.TrimSpace(right))
			if err != nil {
				return nil, fmt.Errorf("范围 %q 结束地址：%w", token, err)
			}
			a1, a2 := c1[0].Area, c2[0].Area
			if a1 != modbus.AreaNone && a2 != modbus.AreaNone && a1 != a2 {
				return nil, fmt.Errorf("范围 %q 起止地址数据区不一致", token)
			}
			area := a1
			if area == modbus.AreaNone {
				area = a2
			}
			if c2[0].Offset < c1[0].Offset {
				return nil, fmt.Errorf("范围 %q 结束地址小于起始地址", token)
			}
			ar = AddrRange{Area: area, Start: c1[0].Offset, Count: int(c2[0].Offset) - int(c1[0].Offset) + 1}
		} else {
			cands, err := modbus.ParseAddress(token)
			if err != nil {
				return nil, fmt.Errorf("范围 %q：%w", token, err)
			}
			ar = AddrRange{Area: cands[0].Area, Start: cands[0].Offset, Count: 1}
		}
		if err := ar.Validate(); err != nil {
			return nil, fmt.Errorf("范围 %q：%w", token, err)
		}
		out = append(out, ar)
	}
	if len(out) == 0 {
		return nil, errors.New("地址范围不能为空")
	}
	return out, nil
}

// ParseAreas parses comma-separated areas/function codes like "3,4" or "4x,3x,0x,1x".
func ParseAreas(spec string) ([]modbus.Area, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return []modbus.Area{modbus.AreaHoldingRegisters, modbus.AreaInputRegisters}, nil
	}
	var out []modbus.Area
	for _, raw := range strings.Split(spec, ",") {
		s := strings.ToLower(strings.TrimSpace(raw))
		if s == "" {
			continue
		}
		var a modbus.Area
		switch s {
		case "1", "01", "fc01", "0x", "coil", "coils":
			a = modbus.AreaCoils
		case "2", "02", "fc02", "1x", "discrete", "di":
			a = modbus.AreaDiscreteInputs
		case "3", "03", "fc03", "4x", "holding", "hr":
			a = modbus.AreaHoldingRegisters
		case "4", "04", "fc04", "3x", "input", "ir":
			a = modbus.AreaInputRegisters
		default:
			return nil, fmt.Errorf("不支持的区域或功能码 %q（支持 1/2/3/4 或 0x/1x/3x/4x）", raw)
		}
		if !slices.Contains(out, a) {
			out = append(out, a)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("至少指定一个有效数据区")
	}
	return out, nil
}

func isValidArea(a modbus.Area) bool {
	return a == modbus.AreaCoils || a == modbus.AreaDiscreteInputs ||
		a == modbus.AreaInputRegisters || a == modbus.AreaHoldingRegisters
}

func isBitArea(a modbus.Area) bool {
	return a == modbus.AreaCoils || a == modbus.AreaDiscreteInputs
}

func areaName(a modbus.Area) string {
	switch a {
	case modbus.AreaCoils:
		return "0x"
	case modbus.AreaDiscreteInputs:
		return "1x"
	case modbus.AreaInputRegisters:
		return "3x"
	case modbus.AreaHoldingRegisters:
		return "4x"
	default:
		return ""
	}
}

// Cursor records scan progress so an interrupted full or segmented scan can resume cleanly.
type Cursor struct {
	Slave      byte        `json:"slave"`
	Area       modbus.Area `json:"area"`
	NextOffset uint32      `json:"nextOffset"`
	Complete   bool        `json:"complete,omitempty"`
}

// Query configures offline value/feature matching over scanned raw registers and coils.
type Query struct {
	Kind            QueryKind          `json:"kind,omitempty"`
	Target          float64            `json:"target,omitempty"`
	Tolerance       float64            `json:"tolerance,omitempty"`
	TryCommonScales bool               `json:"tryCommonScales,omitempty"`
	Types           []modbus.DataType  `json:"types,omitempty"`
	Orders          []modbus.ByteOrder `json:"orders,omitempty"`
	Hex             string             `json:"hex,omitempty"`
	Needle          string             `json:"needle,omitempty"`
	BitValue        *bool              `json:"bitValue,omitempty"`
}

func (q *Query) Normalize() error {
	if q.Kind == "" {
		q.Kind = QueryAny
	}
	switch q.Kind {
	case QueryAny, QueryNumber, QueryHex, QueryString, QueryBit:
	default:
		return fmt.Errorf("不支持的匹配模式 %q", q.Kind)
	}
	if math.IsNaN(q.Target) || math.IsInf(q.Target, 0) {
		return errors.New("目标值应为有限数字")
	}
	if math.IsNaN(q.Tolerance) || math.IsInf(q.Tolerance, 0) || q.Tolerance < 0 {
		return errors.New("容差应为非负有限数字")
	}
	if q.Kind == QueryString && strings.TrimSpace(q.Needle) == "" {
		return errors.New("字符串搜索关键词不能为空")
	}
	if q.Kind == QueryHex {
		cleaned := strings.NewReplacer(" ", "", "\t", "", "0x", "", "0X", "", "-", "", ":", "").Replace(strings.TrimSpace(q.Hex))
		if cleaned == "" {
			return errors.New("十六进制搜索内容不能为空")
		}
		if len(cleaned)%2 != 0 {
			return errors.New("十六进制搜索内容长度必须为偶数个字符")
		}
		if _, err := hex.DecodeString(cleaned); err != nil {
			return fmt.Errorf("十六进制搜索内容无效：%w", err)
		}
	}
	return nil
}

// SearchSpec configures Stage 2 read-only register scanning.
type SearchSpec struct {
	Slaves                 []byte        `json:"slaves"`
	Areas                  []modbus.Area `json:"areas,omitempty"`
	Mode                   RangeMode     `json:"mode,omitempty"`
	Ranges                 []AddrRange   `json:"ranges,omitempty"`
	Strategy               FullStrategy  `json:"strategy,omitempty"`
	Query                  Query         `json:"query,omitempty"`
	Timeout                time.Duration `json:"timeout,omitempty"`
	ChunkRegs              int           `json:"chunkRegs,omitempty"`
	RequestDelay           time.Duration `json:"requestDelay,omitempty"`
	MaxConsecutiveTimeouts int           `json:"maxConsecutiveTimeouts,omitempty"`
	MaxCandidates          int           `json:"maxCandidates,omitempty"`
	Resume                 *Cursor       `json:"resume,omitempty"`
	knownOnline            map[byte]bool // populated internally by Stage 1 Discover
}

func (s *SearchSpec) Normalize() error {
	return s.normalize(true)
}

// ValidateForDiscover checks Stage 2 search parameters upfront (allowing empty Slaves when autoSlaves is true).
func (s *SearchSpec) ValidateForDiscover(autoSlaves bool) error {
	cp := *s
	return cp.normalize(!autoSlaves)
}

func (s *SearchSpec) normalize(requireSlaves bool) error {
	if requireSlaves && len(s.Slaves) == 0 {
		return errors.New("至少指定一个站号（1–255）")
	}
	dedupSlaves := make([]byte, 0, len(s.Slaves))
	for _, id := range s.Slaves {
		if id == 0 {
			return errors.New("站号 0 是广播地址，禁止用于寄存器搜索")
		}
		if !slices.Contains(dedupSlaves, id) {
			dedupSlaves = append(dedupSlaves, id)
		}
	}
	s.Slaves = dedupSlaves

	if len(s.Areas) == 0 {
		// Derive areas from explicit ranges if provided; otherwise default to FC03 + FC04.
		for _, r := range s.Ranges {
			if r.Area != modbus.AreaNone && !slices.Contains(s.Areas, r.Area) {
				s.Areas = append(s.Areas, r.Area)
			}
		}
		if len(s.Areas) == 0 {
			s.Areas = []modbus.Area{modbus.AreaHoldingRegisters, modbus.AreaInputRegisters}
		}
	}
	for _, a := range s.Areas {
		if !isValidArea(a) {
			return fmt.Errorf("仅支持只读数据区 0x/1x/3x/4x，收到 %d", a)
		}
	}

	if s.Mode == "" {
		s.Mode = ModeSegmented
	}
	switch s.Mode {
	case ModeSegmented:
		if len(s.Ranges) == 0 {
			s.Ranges = []AddrRange{{Start: 0, Count: DefaultSegmentedCount}}
		}
		for _, r := range s.Ranges {
			if err := r.Validate(); err != nil {
				return err
			}
			if r.Area != modbus.AreaNone && !slices.Contains(s.Areas, r.Area) {
				s.Areas = append(s.Areas, r.Area)
			}
		}
		if s.Strategy == "" {
			s.Strategy = StrategyExact
		}
	case ModeFull:
		if s.Strategy == "" {
			s.Strategy = StrategyFast
		}
		if s.Strategy != StrategyExact && s.Strategy != StrategyFast {
			return fmt.Errorf("不支持的全量搜索策略 %q（支持 exact / fast）", s.Strategy)
		}
	default:
		return fmt.Errorf("不支持的范围模式 %q（支持 segmented / full）", s.Mode)
	}

	if err := s.Query.Normalize(); err != nil {
		return err
	}
	if s.ChunkRegs < 0 || s.ChunkRegs > MaxChunkRegs {
		return fmt.Errorf("单次批量寄存器数量应为 1–%d", MaxChunkRegs)
	}
	if s.RequestDelay < 0 || s.RequestDelay > MaxRequestDelay {
		return fmt.Errorf("请求间隔应在 0–%d ms", MaxRequestDelay.Milliseconds())
	}
	if s.MaxConsecutiveTimeouts <= 0 {
		s.MaxConsecutiveTimeouts = DefaultMaxConsecutiveTimeouts
	}
	if s.MaxCandidates <= 0 {
		s.MaxCandidates = DefaultMaxCandidates
	}
	return nil
}

// Validate checks Stage 1 and Stage 2 parameters upfront before sending any bus requests.
func (d DiscoverSpec) Validate() error {
	if d.AutoScanSlaves || d.SlavesOnly {
		from, to := d.FromSlave, d.ToSlave
		if from == 0 && to == 0 {
			from, to = 1, 247
		}
		toTimeout := d.SlaveTimeout
		if toTimeout == 0 {
			toTimeout = 200 * time.Millisecond
		}
		if err := slavescan.Validate(from, to, toTimeout); err != nil {
			return err
		}
	}
	if d.SlavesOnly {
		return nil
	}
	return d.Search.ValidateForDiscover(d.AutoScanSlaves)
}

// CandidateWordWidth returns the number of 16-bit registers occupied by a Candidate (at least 1).
func CandidateWordWidth(c Candidate) int {
	if c.Type == modbus.DataType("STRING") || c.Type == modbus.DataType("HEX") {
		if n := len(strings.Fields(c.Hex)); n > 0 {
			return n
		}
		return 1
	}
	if w := c.Type.Registers(); w > 0 {
		return w
	}
	return 1
}

// ValidateRefineSpec validates Refine parameters upfront before connecting or overwriting snapshots.
func ValidateRefineSpec(spec RefineSpec) error {
	delta := spec.Delta
	if delta == "" {
		delta = DeltaChanged
	}
	switch delta {
	case DeltaInitial, DeltaToggle, DeltaAny, DeltaEq, DeltaChanged, DeltaUnchanged, DeltaInc, DeltaDec:
	default:
		return fmt.Errorf("不支持的二次筛选条件 %q", spec.Delta)
	}
	if math.IsNaN(spec.Target) || math.IsInf(spec.Target, 0) {
		return errors.New("二次筛选目标值应为有限数字")
	}
	if math.IsNaN(spec.Tolerance) || math.IsInf(spec.Tolerance, 0) || spec.Tolerance < 0 {
		return errors.New("二次筛选容差应为非负有限数字")
	}
	return nil
}

// EstimateMinRequests estimates the minimum number of bus requests for the given spec.
func (s SearchSpec) EstimateMinRequests() int {
	spec := s
	if err := spec.Normalize(); err != nil {
		return 0
	}
	total := 0
	for _, a := range spec.Areas {
		chunk := DefaultChunkRegs
		if spec.ChunkRegs > 0 {
			chunk = spec.ChunkRegs
		}
		if isBitArea(a) {
			chunk = DefaultChunkBits
		}
		ranges := spec.rangesForArea(a)
		for _, r := range ranges {
			total += (r.Count + chunk - 1) / chunk
		}
	}
	return total * len(spec.Slaves)
}

func (s SearchSpec) rangesForArea(area modbus.Area) []AddrRange {
	if s.Mode == ModeFull {
		return []AddrRange{{Area: area, Start: 0, Count: 65536}}
	}
	var raw []AddrRange
	for _, r := range s.Ranges {
		if r.Area == modbus.AreaNone || r.Area == area {
			raw = append(raw, AddrRange{Area: area, Start: r.Start, Count: r.Count})
		}
	}
	if len(raw) <= 1 {
		return raw
	}
	slices.SortFunc(raw, func(a, b AddrRange) int {
		if a.Start != b.Start {
			if a.Start < b.Start {
				return -1
			}
			return 1
		}
		return a.Count - b.Count
	})
	merged := []AddrRange{raw[0]}
	for _, cur := range raw[1:] {
		last := &merged[len(merged)-1]
		lastEnd := uint32(last.Start) + uint32(last.Count)
		curStart := uint32(cur.Start)
		curEnd := curStart + uint32(cur.Count)
		if curStart <= lastEnd {
			if curEnd > lastEnd {
				last.Count = int(curEnd - uint32(last.Start))
			}
		} else {
			merged = append(merged, cur)
		}
	}
	return merged
}

// SlaveHitSummary captures a Stage 1 discovered Slave ID.
type SlaveHitSummary struct {
	Slave           byte        `json:"slave"`
	Probe           string      `json:"probe"`
	RTTMS           float64     `json:"rttMs"`
	Note            string      `json:"note"`
	ExceptionCode   byte        `json:"exceptionCode,omitempty"`
	RecommendedArea modbus.Area `json:"recommendedArea,omitempty"`
}

// RegisterEntry stores a single readable register or bit value observed on the bus.
type RegisterEntry struct {
	Slave      byte        `json:"slave"`
	Area       modbus.Area `json:"area"`
	AreaName   string      `json:"areaName"`
	Offset     uint16      `json:"offset"`
	Ref        string      `json:"ref"`
	Status     string      `json:"status"` // "ok", "exception", "timeout", "error"
	ExcCode    byte        `json:"excCode,omitempty"`
	Error      string      `json:"error,omitempty"`
	Raw        uint16      `json:"raw"`
	InitialRaw *uint16     `json:"initialRaw,omitempty"`
	ToggleMask uint16      `json:"toggleMask,omitempty"`
	PrevRaw    *uint16     `json:"prevRaw,omitempty"`
	Changed    bool        `json:"changed,omitempty"`
	Zero       bool        `json:"zero"`
	BatchOnly  bool        `json:"batchOnly,omitempty"`
}

// Candidate stores an interpreted value match (single or multi-register / bit / string).
type Candidate struct {
	Slave         byte             `json:"slave"`
	Area          modbus.Area      `json:"area"`
	AreaName      string           `json:"areaName"`
	Offset        uint16           `json:"offset"`
	Ref           string           `json:"ref"`
	Type          modbus.DataType  `json:"type"`
	Order         modbus.ByteOrder `json:"order,omitempty"`
	Scale         float64          `json:"scale"`
	Value         float64          `json:"value,omitempty"`
	HasNumeric    bool             `json:"hasNumeric"`
	ValueText     string           `json:"valueText"`
	Hex           string           `json:"hex"`
	Delta         float64          `json:"delta,omitempty"`
	Zero          bool             `json:"zero"`
	Changed       bool             `json:"changed,omitempty"`
	ToggleMask    uint16           `json:"toggleMask,omitempty"`
	PrevValueText string           `json:"prevValueText,omitempty"`
	BatchOnly     bool             `json:"batchOnly,omitempty"`
}

// AddressSpan summarizes a contiguous scanned interval for the Address Map.
type AddressSpan struct {
	Slave        byte        `json:"slave"`
	Area         modbus.Area `json:"area"`
	AreaName     string      `json:"areaName"`
	Start        uint16      `json:"start"`
	End          uint16      `json:"end"`
	Count        int         `json:"count"`
	RefSpan      string      `json:"refSpan"`
	State        SpanState   `json:"state"`
	ExcCode      byte        `json:"excCode,omitempty"`
	NonZeroCount int         `json:"nonZeroCount,omitempty"`
	ZeroCount    int         `json:"zeroCount,omitempty"`
}

// Summary aggregates counters across a Snapshot.
type Summary struct {
	SlavesScanned   int          `json:"slavesScanned"`
	Requests        int          `json:"requests"`
	ReadableEntries int          `json:"readableEntries"`
	NonZeroEntries  int          `json:"nonZeroEntries"`
	ZeroEntries     int          `json:"zeroEntries"`
	ErrorSpans      int          `json:"errorSpans"`
	Candidates      int          `json:"candidates"`
	SkippedSlaves   []byte       `json:"skippedSlaves,omitempty"`
	Truncated       bool         `json:"truncated,omitempty"`
	Canceled        bool         `json:"canceled,omitempty"`
	Strategy        FullStrategy `json:"strategy,omitempty"`
}

// Snapshot is the complete, self-contained output of a Discover, Scan, or Refine run.
type Snapshot struct {
	Version    int               `json:"version"`
	CreatedAt  time.Time         `json:"createdAt"`
	Spec       SearchSpec        `json:"spec"`
	Cursor     *Cursor           `json:"cursor,omitempty"`
	SlaveHits  []SlaveHitSummary `json:"slaveHits,omitempty"`
	Entries    []RegisterEntry   `json:"entries"`
	Spans      []AddressSpan     `json:"spans"`
	Candidates []Candidate       `json:"candidates"`
	Summary    Summary           `json:"summary"`
}

// FilterSpec configures pure local (zero-packet) post-search filtering.
type FilterSpec struct {
	Preset      string      `json:"preset,omitempty"`
	Usable      bool        `json:"usable,omitempty"`
	NonZero     bool        `json:"nonZero,omitempty"`
	ZeroOnly    bool        `json:"zeroOnly,omitempty"`
	ChangedOnly bool        `json:"changedOnly,omitempty"`
	ErrorsOnly  bool        `json:"errorsOnly,omitempty"`
	Slave       byte        `json:"slave,omitempty"`
	Area        modbus.Area `json:"area,omitempty"`
	Min         *float64    `json:"min,omitempty"`
	Max         *float64    `json:"max,omitempty"`
	Text        string      `json:"text,omitempty"`
}

// FilterFromPreset converts a user-facing filter preset into a FilterSpec.
// Supported presets: all, usable, nonzero, zero, changed, error.
func FilterFromPreset(preset string) (FilterSpec, error) {
	switch p := strings.ToLower(strings.TrimSpace(preset)); p {
	case "", "all":
		return FilterSpec{Preset: "all"}, nil
	case "usable":
		return FilterSpec{Preset: "usable", Usable: true}, nil
	case "nonzero", "non-zero", "non_zero":
		return FilterSpec{Preset: "nonzero", Usable: true, NonZero: true}, nil
	case "zero":
		return FilterSpec{Preset: "zero", Usable: true, ZeroOnly: true}, nil
	case "changed":
		return FilterSpec{Preset: "changed", Usable: true, ChangedOnly: true}, nil
	case "error", "errors":
		return FilterSpec{Preset: "error", ErrorsOnly: true}, nil
	default:
		return FilterSpec{}, fmt.Errorf("不支持的筛选预设 %q（支持 all / usable / nonzero / zero / changed / error）", preset)
	}
}

// FilterView holds the local zero-packet filtered view of a Snapshot.
type FilterView struct {
	Filter     FilterSpec      `json:"filter"`
	Entries    []RegisterEntry `json:"entries"`
	Candidates []Candidate     `json:"candidates"`
	Spans      []AddressSpan   `json:"spans"`
}

// Progress reports incremental scan progress for CLI, Desktop, and Web SSE consumers.
type Progress struct {
	Stage      string      `json:"stage"` // "slavescan", "regsearch", "refine"
	Slave      byte        `json:"slave,omitempty"`
	Area       modbus.Area `json:"area,omitempty"`
	Offset     uint32      `json:"offset,omitempty"`
	DoneUnits  int         `json:"doneUnits"`
	TotalUnits int         `json:"totalUnits"`
	Hits       int         `json:"hits"`
	NonZero    int         `json:"nonZero"`
	Requests   int         `json:"requests"`
	Note       string      `json:"note,omitempty"`
}
