package regsearch

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"modbus-ai-studio/internal/modbus"
)

type fakeSlave struct {
	unsupported map[modbus.Area]bool
	regs        map[modbus.Area]map[uint16]uint16
	bits        map[modbus.Area]map[uint16]bool
	timeoutAll  bool
	timeoutAt   map[uint16]bool
}

type fakeClient struct {
	slaves   map[byte]*fakeSlave
	requests int
	onReq    func(req modbus.Request)
}

func (f *fakeClient) Do(ctx context.Context, req modbus.Request) (*modbus.Response, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	f.requests++
	if f.onReq != nil {
		f.onReq(req)
	}
	sl, ok := f.slaves[req.Slave]
	if !ok || sl.timeoutAll {
		return nil, modbus.ErrTimeout
	}
	area := modbus.AreaOf(req.Function)
	if sl.unsupported[area] {
		return nil, &modbus.ExceptionError{Function: req.Function, Code: modbus.ExceptionIllegalFunction}
	}
	for i := 0; i < int(req.Quantity); i++ {
		off := uint16(int(req.Address) + i)
		if sl.timeoutAt[off] {
			return nil, modbus.ErrTimeout
		}
	}
	if isBitArea(area) {
		m := sl.bits[area]
		out := make([]bool, req.Quantity)
		for i := 0; i < int(req.Quantity); i++ {
			off := uint16(int(req.Address) + i)
			v, exists := m[off]
			if !exists {
				return nil, &modbus.ExceptionError{Function: req.Function, Code: modbus.ExceptionIllegalDataAddress}
			}
			out[i] = v
		}
		return &modbus.Response{Function: req.Function, Bits: out}, nil
	}
	m := sl.regs[area]
	out := make([]uint16, req.Quantity)
	for i := 0; i < int(req.Quantity); i++ {
		off := uint16(int(req.Address) + i)
		v, exists := m[off]
		if !exists {
			return nil, &modbus.ExceptionError{Function: req.Function, Code: modbus.ExceptionIllegalDataAddress}
		}
		out[i] = v
	}
	return &modbus.Response{Function: req.Function, Registers: out}, nil
}

func TestDiscoverTwoStageAndFilterUsableNonZero(t *testing.T) {
	f32CDAB, err := modbus.EncodeRaw(modbus.TypeFloat32, modbus.OrderCDAB, 23.51)
	if err != nil {
		t.Fatal(err)
	}
	c := &fakeClient{
		slaves: map[byte]*fakeSlave{
			2: {
				unsupported: map[modbus.Area]bool{modbus.AreaInputRegisters: true},
				regs: map[modbus.Area]map[uint16]uint16{
					modbus.AreaHoldingRegisters: {
						0: 0,
						1: 0,
						2: f32CDAB[0],
						3: f32CDAB[1],
						4: 0,
					},
				},
			},
			5: {
				regs: map[modbus.Area]map[uint16]uint16{
					modbus.AreaHoldingRegisters: {0: 100, 1: 0},
					modbus.AreaInputRegisters:   {0: 250},
				},
			},
		},
	}

	snap, err := Discover(context.Background(), c, DiscoverSpec{
		AutoScanSlaves: true,
		FromSlave:      1,
		ToSlave:        6,
		SlaveTimeout:   50 * time.Millisecond,
		Search: SearchSpec{
			Areas:  []modbus.Area{modbus.AreaHoldingRegisters, modbus.AreaInputRegisters},
			Mode:   ModeSegmented,
			Ranges: []AddrRange{{Start: 0, Count: 10}},
		},
	}, nil)
	if err != nil {
		t.Fatalf("Discover failed: %v", err)
	}
	if len(snap.SlaveHits) != 2 || snap.SlaveHits[0].Slave != 2 || snap.SlaveHits[1].Slave != 5 {
		t.Fatalf("unexpected slave hits: %+v", snap.SlaveHits)
	}
	if snap.Summary.SlavesScanned != 2 {
		t.Fatalf("SlavesScanned = %d, want 2", snap.Summary.SlavesScanned)
	}
	// Verify FC04 on slave 2 was pruned as unsupported_01.
	pruned := false
	for _, sp := range snap.Spans {
		if sp.Slave == 2 && sp.Area == modbus.AreaInputRegisters && sp.State == SpanUnsupported {
			pruned = true
		}
	}
	if !pruned {
		t.Fatalf("expected FC04 on slave 2 to be pruned as unsupported_01: %+v", snap.Spans)
	}

	// Filter usable vs nonzero vs zero vs error locally (0 extra bus requests).
	reqBefore := c.requests
	usable, _ := FilterFromPreset("usable")
	vUsable := FilterSnapshot(snap, usable)
	if len(vUsable.Entries) != 8 {
		t.Fatalf("usable entries = %d, want 8", len(vUsable.Entries))
	}

	nz, _ := FilterFromPreset("nonzero")
	vNZ := FilterSnapshot(snap, nz)
	if len(vNZ.Entries) != 4 {
		t.Fatalf("nonzero entries = %d, want 4 (%+v)", len(vNZ.Entries), vNZ.Entries)
	}
	for _, e := range vNZ.Entries {
		if e.Status != "ok" || e.Zero || e.Raw == 0 {
			t.Fatalf("non-zero filter leaked entry: %+v", e)
		}
	}

	zf, _ := FilterFromPreset("zero")
	vZero := FilterSnapshot(snap, zf)
	if len(vZero.Entries) != 4 {
		t.Fatalf("zero entries = %d, want 4", len(vZero.Entries))
	}

	ef, _ := FilterFromPreset("error")
	vErr := FilterSnapshot(snap, ef)
	if len(vErr.Spans) == 0 {
		t.Fatalf("expected non-empty error spans")
	}
	if c.requests != reqBefore {
		t.Fatalf("local filtering sent %d extra bus requests", c.requests-reqBefore)
	}

	// Match FLOAT32 CDAB 23.51 offline.
	cands, trunc := MatchEntries(snap.Entries, Query{
		Kind:      QueryNumber,
		Target:    23.51,
		Tolerance: 0.05,
		Types:     []modbus.DataType{modbus.TypeFloat32},
	}, 100)
	if trunc || len(cands) == 0 {
		t.Fatalf("expected FLOAT32 23.51 candidate, got %+v", cands)
	}
	if cands[0].Slave != 2 || cands[0].Offset != 2 || cands[0].Order != modbus.OrderCDAB {
		t.Fatalf("unexpected top match: %+v", cands[0])
	}
}

func TestFullScanFastJumpAndBoundary65535(t *testing.T) {
	// Place valid data near 0 and at 65534..65535 with a huge empty desert in between.
	regs := map[uint16]uint16{
		0:     11,
		1:     22,
		65534: 333,
		65535: 444,
	}
	c := &fakeClient{
		slaves: map[byte]*fakeSlave{
			1: {regs: map[modbus.Area]map[uint16]uint16{modbus.AreaHoldingRegisters: regs}},
		},
	}

	snap, err := Scan(context.Background(), c, SearchSpec{
		Slaves:   []byte{1},
		Areas:    []modbus.Area{modbus.AreaHoldingRegisters},
		Mode:     ModeFull,
		Strategy: StrategyFast,
	}, nil)
	if err != nil {
		t.Fatalf("full fast scan failed: %v", err)
	}
	if snap.Cursor == nil || !snap.Cursor.Complete {
		t.Fatalf("expected complete cursor, got %+v", snap.Cursor)
	}
	// Fast jump must avoid 1000+ requests across a 65k desert.
	if snap.Summary.Requests > 400 {
		t.Fatalf("fast jump used too many requests: %d", snap.Summary.Requests)
	}
	found := map[uint16]uint16{}
	for _, e := range snap.Entries {
		found[e.Offset] = e.Raw
	}
	for k, want := range regs {
		if found[k] != want {
			t.Fatalf("missing/wrong offset %d: got %d, want %d", k, found[k], want)
		}
	}
}

func TestRefineAndDeltaConvergence(t *testing.T) {
	hold := map[uint16]uint16{0: 100, 1: 200, 2: 300, 3: 0}
	c := &fakeClient{
		slaves: map[byte]*fakeSlave{
			1: {regs: map[modbus.Area]map[uint16]uint16{modbus.AreaHoldingRegisters: hold}},
		},
	}

	snap1, err := Scan(context.Background(), c, SearchSpec{
		Slaves: []byte{1},
		Areas:  []modbus.Area{modbus.AreaHoldingRegisters},
		Mode:   ModeSegmented,
		Ranges: []AddrRange{{Start: 0, Count: 4}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	// Simulate field change: offset 1 increases, offset 2 decreases, offset 0 stays static.
	hold[1] = 250
	hold[2] = 150

	incSnap, err := Refine(context.Background(), c, snap1, RefineSpec{
		Filter: FilterSpec{Usable: true, NonZero: true},
		Delta:  DeltaInc,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(incSnap.Candidates) != 1 || incSnap.Candidates[0].Offset != 1 || incSnap.Candidates[0].Value != 250 {
		t.Fatalf("expected only offset 1 to increase to 250, got %+v", incSnap.Candidates)
	}
	if !incSnap.Candidates[0].Changed || incSnap.Candidates[0].PrevValueText != "200" {
		t.Fatalf("expected Changed=true PrevValueText=200, got %+v", incSnap.Candidates[0])
	}
}

func TestTimeoutCircuitBreakerAndValidation(t *testing.T) {
	// Reject broadcast slave 0 and NaN target.
	if _, err := Scan(context.Background(), &fakeClient{}, SearchSpec{Slaves: []byte{0}}, nil); err == nil {
		t.Fatal("expected broadcast slave 0 to be rejected")
	}
	if _, err := Scan(context.Background(), &fakeClient{}, SearchSpec{
		Slaves: []byte{1},
		Query:  Query{Kind: QueryNumber, Target: math.NaN()},
	}, nil); err == nil {
		t.Fatal("expected NaN target to be rejected")
	}

	// Consecutive timeouts skip unresponsive slave.
	c := &fakeClient{slaves: map[byte]*fakeSlave{1: {timeoutAll: true}}}
	snap, err := Scan(context.Background(), c, SearchSpec{
		Slaves:                 []byte{1},
		Areas:                  []modbus.Area{modbus.AreaHoldingRegisters},
		Mode:                   ModeSegmented,
		Ranges:                 []AddrRange{{Start: 0, Count: 2000}},
		MaxConsecutiveTimeouts: 3,
	}, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(snap.Summary.SkippedSlaves) != 1 || snap.Summary.SkippedSlaves[0] != 1 {
		t.Fatalf("expected slave 1 skipped, got %+v", snap.Summary.SkippedSlaves)
	}
	if snap.Summary.Requests != 3 {
		t.Fatalf("expected circuit breaker at 3 requests, got %d", snap.Summary.Requests)
	}
}

func TestResumeMergeSnapshotAndCSVExport(t *testing.T) {
	hold := map[uint16]uint16{}
	for i := uint16(0); i < 300; i++ {
		hold[i] = i + 1
	}
	ctx, cancel := context.WithCancel(context.Background())
	c := &fakeClient{
		slaves: map[byte]*fakeSlave{
			1: {regs: map[modbus.Area]map[uint16]uint16{modbus.AreaHoldingRegisters: hold}},
		},
	}
	c.onReq = func(req modbus.Request) {
		if c.requests == 2 {
			cancel()
		}
	}

	partial, err := Scan(ctx, c, SearchSpec{
		Slaves: []byte{1},
		Areas:  []modbus.Area{modbus.AreaHoldingRegisters},
		Mode:   ModeSegmented,
		Ranges: []AddrRange{{Start: 0, Count: 300}},
	}, nil)
	if err != nil || !partial.Summary.Canceled || partial.Cursor == nil || partial.Cursor.Complete {
		t.Fatalf("expected canceled partial snapshot with resume cursor, got err=%v summary=%+v cursor=%+v", err, partial.Summary, partial.Cursor)
	}

	c.onReq = nil
	resumedSpec := partial.Spec
	resumedSpec.Resume = partial.Cursor
	rest, err := Scan(context.Background(), c, resumedSpec, nil)
	if err != nil {
		t.Fatal(err)
	}
	merged := MergeSnapshots(partial, rest)
	if merged.Summary.ReadableEntries != 300 {
		t.Fatalf("merged readable entries = %d, want 300", merged.Summary.ReadableEntries)
	}

	// Snapshot round-trip and CSV export with formula neutralization.
	snapPath := filepath.Join(t.TempDir(), "snap.json")
	if err := SaveSnapshot(snapPath, merged); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadSnapshot(snapPath)
	if err != nil || loaded.Summary.ReadableEntries != 300 {
		t.Fatalf("LoadSnapshot failed: err=%v loaded=%+v", err, loaded.Summary)
	}

	// Verify directory path is rejected as non-regular file.
	if _, err := LoadSnapshot(t.TempDir()); err == nil {
		t.Fatal("expected directory load to fail")
	}

	// Verify CSV formula neutralization on STRING candidate starting with '='.
	formulaView := FilterView{
		Candidates: []Candidate{{
			Slave: 1, Area: modbus.AreaHoldingRegisters, AreaName: "4x", Offset: 0, Ref: "40001",
			Type: modbus.DataType("STRING"), Order: modbus.OrderAB, Scale: 1, ValueText: "=CMD|'/C calc'", Hex: "3D43",
		}},
	}
	csvBytes, err := ExportDraftCSV(formulaView)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(csvBytes, []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatal("missing UTF-8 BOM")
	}
	rows, err := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(csvBytes, []byte{0xEF, 0xBB, 0xBF}))).ReadAll()
	if err != nil || len(rows) != 2 {
		t.Fatalf("unexpected csv rows: err=%v rows=%v", err, rows)
	}
	if !strings.HasPrefix(rows[1][12], "'=") {
		t.Fatalf("expected formula value escaped, got %q", rows[1][12])
	}

	// Clean up unused os import check via Stat.
	if _, err := os.Stat(snapPath); err != nil {
		t.Fatal(err)
	}

	// Verify Markdown report, clipboard TSV, and error-span CSV export.
	errView := FilterView{
		Filter: FilterSpec{Preset: "error", ErrorsOnly: true},
		Spans:  []AddressSpan{{Slave: 1, Area: modbus.AreaHoldingRegisters, AreaName: "4x", Start: 10, End: 19, Count: 10, RefSpan: "40011–40020", State: SpanIllegal, ExcCode: 0x02}},
	}
	errCSV, err := ExportDraftCSV(errView)
	if err != nil || !strings.Contains(string(errCSV), "起始地址,结束地址") || !strings.Contains(string(errCSV), "0x02") {
		t.Fatalf("error-span CSV export failed: err=%v csv=%q", err, string(errCSV))
	}
	md := string(ExportMarkdownReport(merged, FilterSnapshot(merged, FilterSpec{Preset: "nonzero", Usable: true, NonZero: true})))
	if !strings.Contains(md, "# Modbus 站号与寄存器只读搜索报告") || !strings.Contains(md, "## 汇总统计") {
		t.Fatalf("markdown report missing sections: %q", md[:min(len(md), 200)])
	}
	tsv := FormatClipboardText(FilterSnapshot(merged, FilterSpec{Preset: "nonzero", Usable: true, NonZero: true}))
	if !strings.Contains(tsv, "站号\t区域\t地址") {
		t.Fatalf("clipboard TSV missing header: %q", tsv[:min(len(tsv), 120)])
	}
}

func TestStringAndScaleMatching(t *testing.T) {
	// "AB12" in AB order = 0x4142, 0x3132; scaled int 235 * 0.1 = 23.5 at offset 10.
	entries := []RegisterEntry{
		{Slave: 1, Area: modbus.AreaHoldingRegisters, AreaName: "4x", Offset: 0, Ref: "40001", Status: "ok", Raw: 0x4142},
		{Slave: 1, Area: modbus.AreaHoldingRegisters, AreaName: "4x", Offset: 1, Ref: "40002", Status: "ok", Raw: 0x3132},
		{Slave: 1, Area: modbus.AreaHoldingRegisters, AreaName: "4x", Offset: 10, Ref: "40011", Status: "ok", Raw: 235},
	}
	strCands, _ := MatchEntries(entries, Query{Kind: QueryString, Needle: "ab12"}, 50)
	if len(strCands) == 0 || strCands[0].Order != modbus.OrderAB || strCands[0].Offset != 0 {
		t.Fatalf("expected STRING AB match at offset 0, got %+v", strCands)
	}
	scCands, _ := MatchEntries(entries, Query{
		Kind:            QueryNumber,
		Target:          23.5,
		Tolerance:       0.01,
		TryCommonScales: true,
		Types:           []modbus.DataType{modbus.TypeUint16},
	}, 50)
	if len(scCands) == 0 || scCands[0].Offset != 10 || scCands[0].Scale != 0.1 {
		t.Fatalf("expected scaled UINT16 match (scale 0.1) at offset 10, got %+v", scCands)
	}

	// Odd-byte STRING match with leading 0x00 must not leak a NUL control character in ValueText.
	oddEntries := []RegisterEntry{
		{Slave: 1, Area: modbus.AreaHoldingRegisters, AreaName: "4x", Offset: 0, Ref: "40001", Status: "ok", Raw: 0x0041},
		{Slave: 1, Area: modbus.AreaHoldingRegisters, AreaName: "4x", Offset: 1, Ref: "40002", Status: "ok", Raw: 0x4231},
	}
	oddCands, _ := MatchEntries(oddEntries, Query{Kind: QueryString, Needle: "AB1"}, 10)
	if len(oddCands) == 0 || strings.ContainsRune(oddCands[0].ValueText, '\x00') || oddCands[0].ValueText != "AB1" {
		t.Fatalf("expected clean odd-byte STRING match without NUL, got %+v", oddCands)
	}
}

func TestAuditFixesValidationResumeBoundaryAndRefineMultiWord(t *testing.T) {
	// 1. Invalid Hex query and invalid Stage 2 strategy must fail BEFORE Stage 1 sends any bus request.
	c := &fakeClient{slaves: map[byte]*fakeSlave{1: {regs: map[modbus.Area]map[uint16]uint16{modbus.AreaHoldingRegisters: {0: 1}}}}}
	if _, err := Discover(context.Background(), c, DiscoverSpec{
		AutoScanSlaves: true, FromSlave: 1, ToSlave: 2,
		Search: SearchSpec{Mode: ModeFull, Strategy: FullStrategy("bogus")},
	}, nil); err == nil || c.requests != 0 {
		t.Fatalf("invalid strategy should fail before Stage 1: err=%v reqs=%d", err, c.requests)
	}
	if _, err := Discover(context.Background(), c, DiscoverSpec{
		AutoScanSlaves: true, FromSlave: 1, ToSlave: 2,
		Search: SearchSpec{Query: Query{Kind: QueryHex, Hex: "ABC"}},
	}, nil); err == nil || c.requests != 0 {
		t.Fatalf("odd-length hex query should fail before Stage 1: err=%v reqs=%d", err, c.requests)
	}

	// 2. Stage 1 requests must be reflected in Summary.Requests even when 0 slaves respond.
	emptyBus := &fakeClient{slaves: map[byte]*fakeSlave{}}
	emptySnap, err := Discover(context.Background(), emptyBus, DiscoverSpec{
		AutoScanSlaves: true, FromSlave: 1, ToSlave: 2, SlaveTimeout: 20 * time.Millisecond,
		Search: SearchSpec{Mode: ModeSegmented, Ranges: []AddrRange{{Start: 0, Count: 4}}},
	}, nil)
	if err != nil || emptySnap.Summary.Requests == 0 || emptySnap.Summary.Requests != emptyBus.requests {
		t.Fatalf("expected Stage 1 requests counted on 0-hit discover: err=%v summary=%+v actual=%d", err, emptySnap.Summary, emptyBus.requests)
	}

	// 3. Resume across area boundary: cursor sits at NextOffset == segEnd of Area 1, must scan Area 2.
	multiArea := &fakeClient{
		slaves: map[byte]*fakeSlave{
			1: {regs: map[modbus.Area]map[uint16]uint16{
				modbus.AreaHoldingRegisters: {0: 11, 1: 12},
				modbus.AreaInputRegisters:   {0: 21, 1: 22},
			}},
		},
	}
	resumed, err := Scan(context.Background(), multiArea, SearchSpec{
		Slaves: []byte{1},
		Areas:  []modbus.Area{modbus.AreaHoldingRegisters, modbus.AreaInputRegisters},
		Mode:   ModeSegmented,
		Ranges: []AddrRange{{Start: 0, Count: 2}},
		Resume: &Cursor{Slave: 1, Area: modbus.AreaHoldingRegisters, NextOffset: 2},
	}, nil)
	if err != nil || len(resumed.Entries) != 2 || resumed.Entries[0].Area != modbus.AreaInputRegisters || resumed.Entries[0].Raw != 21 {
		t.Fatalf("resume across area boundary failed: err=%v entries=%+v", err, resumed.Entries)
	}

	// 4. Refine on FLOAT32 (DeltaEq + low-word wraparound DeltaInc) must keep backing Entries for chained Refine.
	f1, _ := modbus.EncodeRaw(modbus.TypeFloat32, modbus.OrderCDAB, 23.99)
	f2, _ := modbus.EncodeRaw(modbus.TypeFloat32, modbus.OrderCDAB, 24.01)
	f3, _ := modbus.EncodeRaw(modbus.TypeFloat32, modbus.OrderCDAB, 25.00)
	hold := map[uint16]uint16{0: f1[0], 1: f1[1], 2: 0x4142, 3: 0x3132}
	fc := &fakeClient{slaves: map[byte]*fakeSlave{1: {regs: map[modbus.Area]map[uint16]uint16{modbus.AreaHoldingRegisters: hold}}}}

	snapF, err := Scan(context.Background(), fc, SearchSpec{
		Slaves: []byte{1}, Areas: []modbus.Area{modbus.AreaHoldingRegisters},
		Mode: ModeSegmented, Ranges: []AddrRange{{Start: 0, Count: 4}},
		Query: Query{Kind: QueryNumber, Target: 24.0, Tolerance: 0.1, Types: []modbus.DataType{modbus.TypeFloat32}, Orders: []modbus.ByteOrder{modbus.OrderCDAB}},
	}, nil)
	if err != nil || len(snapF.Candidates) != 1 {
		t.Fatalf("initial float32 scan failed: err=%v cands=%+v", err, snapF.Candidates)
	}
	hold[0], hold[1] = f2[0], f2[1]
	ref1, err := Refine(context.Background(), fc, snapF, RefineSpec{Filter: FilterSpec{Usable: true}, Delta: DeltaInc}, nil)
	if err != nil || len(ref1.Candidates) != 1 || len(ref1.Entries) != 2 {
		t.Fatalf("float32 refine DeltaInc lost backing entries: err=%v cands=%+v entries=%+v", err, ref1.Candidates, ref1.Entries)
	}
	hold[0], hold[1] = f3[0], f3[1]
	ref2, err := Refine(context.Background(), fc, ref1, RefineSpec{Filter: FilterSpec{Usable: true}, Delta: DeltaEq, Target: 25.0, Tolerance: 0.01}, nil)
	if err != nil || len(ref2.Candidates) != 1 || len(ref2.Entries) != 2 {
		t.Fatalf("chained float32 refine DeltaEq failed: err=%v cands=%+v entries=%+v", err, ref2.Candidates, ref2.Entries)
	}

	// 5. Refine on STRING must re-decode ASCII ValueText instead of replacing with raw Hex.
	snapS, err := Scan(context.Background(), fc, SearchSpec{
		Slaves: []byte{1}, Areas: []modbus.Area{modbus.AreaHoldingRegisters},
		Mode: ModeSegmented, Ranges: []AddrRange{{Start: 2, Count: 2}},
		Query: Query{Kind: QueryString, Needle: "AB12"},
	}, nil)
	if err != nil || len(snapS.Candidates) != 1 {
		t.Fatalf("initial string scan failed: err=%v cands=%+v", err, snapS.Candidates)
	}
	hold[2], hold[3] = 0x4344, 0x3334 // "CD34"
	refS, err := Refine(context.Background(), fc, snapS, RefineSpec{Filter: FilterSpec{Usable: true}, Delta: DeltaChanged}, nil)
	if err != nil || len(refS.Candidates) != 1 || refS.Candidates[0].ValueText != "CD34" || refS.Candidates[0].PrevValueText != "AB12" {
		t.Fatalf("string refine corrupted ValueText: err=%v cands=%+v", err, refS.Candidates)
	}
}

type cappedClient struct {
	maxQty   uint16
	excCode  modbus.ExceptionCode
	busyOnce bool
	regs     map[uint16]uint16
	requests int
}

func (c *cappedClient) Do(ctx context.Context, req modbus.Request) (*modbus.Response, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	c.requests++
	if c.busyOnce {
		c.busyOnce = false
		return nil, &modbus.ExceptionError{Function: req.Function, Code: modbus.ExceptionSlaveDeviceBusy}
	}
	if c.maxQty > 0 && req.Quantity > c.maxQty {
		return nil, &modbus.ExceptionError{Function: req.Function, Code: c.excCode}
	}
	out := make([]uint16, req.Quantity)
	for i := 0; i < int(req.Quantity); i++ {
		off := uint16(int(req.Address) + i)
		v, ok := c.regs[off]
		if !ok {
			return nil, &modbus.ExceptionError{Function: req.Function, Code: modbus.ExceptionIllegalDataAddress}
		}
		out[i] = v
	}
	return &modbus.Response{Function: req.Function, Registers: out}, nil
}

func TestPerformanceAndStabilityAdaptiveChunkBusyAndSilentDrop(t *testing.T) {
	regs300 := make(map[uint16]uint16, 300)
	for i := uint16(0); i < 300; i++ {
		regs300[i] = i + 1
	}

	// A. Device capping reads at 64 regs with 0x03 Illegal Data Value must adapt and read all 300 regs.
	cap03 := &cappedClient{maxQty: 64, excCode: modbus.ExceptionIllegalDataValue, regs: regs300}
	snap03, err := Scan(context.Background(), cap03, SearchSpec{
		Slaves: []byte{1}, Areas: []modbus.Area{modbus.AreaHoldingRegisters},
		Mode: ModeSegmented, Ranges: []AddrRange{{Start: 0, Count: 300}},
	}, nil)
	if err != nil || snap03.Summary.ReadableEntries != 300 || snap03.Summary.Requests > 8 {
		t.Fatalf("0x03 adaptive chunk failed: err=%v readable=%d reqs=%d", err, snap03.Summary.ReadableEntries, snap03.Summary.Requests)
	}

	// B. Device capping reads at 60 regs with 0x02 Illegal Data Address must learn chunk=60 after first split.
	cap02 := &cappedClient{maxQty: 60, excCode: modbus.ExceptionIllegalDataAddress, regs: regs300}
	snap02, err := Scan(context.Background(), cap02, SearchSpec{
		Slaves: []byte{1}, Areas: []modbus.Area{modbus.AreaHoldingRegisters},
		Mode: ModeSegmented, Ranges: []AddrRange{{Start: 0, Count: 300}},
	}, nil)
	if err != nil || snap02.Summary.ReadableEntries != 300 || snap02.Summary.Requests > 7 {
		t.Fatalf("0x02 adaptive chunk failed: err=%v readable=%d reqs=%d", err, snap02.Summary.ReadableEntries, snap02.Summary.Requests)
	}

	// C. Transient 0x06 Slave Device Busy must back off and succeed without dropping registers.
	busyC := &cappedClient{busyOnce: true, regs: regs300}
	snapBusy, err := Scan(context.Background(), busyC, SearchSpec{
		Slaves: []byte{1}, Areas: []modbus.Area{modbus.AreaHoldingRegisters},
		Mode: ModeSegmented, Ranges: []AddrRange{{Start: 0, Count: 10}},
	}, nil)
	if err != nil || snapBusy.Summary.ReadableEntries != 10 || snapBusy.Summary.ErrorSpans != 0 || snapBusy.Summary.Requests != 2 {
		t.Fatalf("0x06 busy retry failed: err=%v summary=%+v", err, snapBusy.Summary)
	}

	// D. Confirmed-live silent-drop slave (times out on offsets >= 15) must rescue offsets 0..14 via chunk halving.
	silentRegs := map[uint16]uint16{}
	timeoutAt := map[uint16]bool{}
	for i := uint16(0); i < 15; i++ {
		silentRegs[i] = 100 + i
	}
	for i := uint16(15); i < 120; i++ {
		timeoutAt[i] = true
	}
	silentC := &fakeClient{
		slaves: map[byte]*fakeSlave{
			1: {
				regs:      map[modbus.Area]map[uint16]uint16{modbus.AreaHoldingRegisters: silentRegs},
				timeoutAt: timeoutAt,
			},
		},
	}
	snapSilent, err := Discover(context.Background(), silentC, DiscoverSpec{
		AutoScanSlaves: true, FromSlave: 1, ToSlave: 1, SlaveTimeout: 20 * time.Millisecond,
		Search: SearchSpec{
			Areas:                  []modbus.Area{modbus.AreaHoldingRegisters},
			Mode:                   ModeSegmented,
			Ranges:                 []AddrRange{{Start: 0, Count: 120}},
			MaxConsecutiveTimeouts: 6,
		},
	}, nil)
	if err != nil || snapSilent.Summary.ReadableEntries != 15 {
		t.Fatalf("silent-drop live slave failed to rescue 0..14: err=%v summary=%+v", err, snapSilent.Summary)
	}

	// E. Validation rejects out-of-range ChunkRegs and RequestDelay.
	if _, err := Scan(context.Background(), cap03, SearchSpec{Slaves: []byte{1}, ChunkRegs: 126}, nil); err == nil {
		t.Fatal("expected ChunkRegs > 125 rejected")
	}
	if _, err := Scan(context.Background(), cap03, SearchSpec{Slaves: []byte{1}, RequestDelay: -time.Millisecond}, nil); err == nil {
		t.Fatal("expected negative RequestDelay rejected")
	}
}

func BenchmarkMatchEntriesFull65536(b *testing.B) {
	entries := make([]RegisterEntry, 65536)
	for i := range entries {
		entries[i] = RegisterEntry{
			Slave: 1, Area: modbus.AreaHoldingRegisters, AreaName: "4x",
			Offset: uint16(i), Ref: modbus.Reference(modbus.AreaHoldingRegisters, uint16(i)),
			Status: "ok", Raw: uint16(i), Zero: i == 0,
		}
	}
	q := Query{Kind: QueryNumber, Target: 23.51, Tolerance: 0.01, TryCommonScales: true}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		MatchEntries(entries, q, DefaultMaxCandidates)
	}
}

func TestFieldSearchFromZero(t *testing.T) {
	hold := map[uint16]uint16{0: 0, 1: 7, 2: 0}
	area := modbus.AreaHoldingRegisters
	c := &fakeClient{slaves: map[byte]*fakeSlave{1: {regs: map[modbus.Area]map[uint16]uint16{area: hold}}}}
	base, err := Scan(context.Background(), c, SearchSpec{MaxCandidates: 2, Slaves: []byte{1}, Areas: []modbus.Area{area}, Mode: ModeSegmented, Ranges: []AddrRange{{Start: 0, Count: 3}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	refine := func(s Snapshot, d RefineDelta) Snapshot {
		t.Helper()
		got, err := Refine(context.Background(), c, s, RefineSpec{Filter: FilterSpec{Usable: true}, Delta: d}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	hold[0], hold[2] = 33, 1
	first := refine(base, DeltaToggle)
	if !base.Summary.Truncated || len(first.Candidates) != 2 || first.Candidates[1].Offset != 2 || first.Candidates[1].ToggleMask != 1 {
		t.Fatalf("missing zero baseline: %+v", first.Candidates)
	}
	hold[0], hold[2] = 1, 3
	data, err := json.Marshal(first)
	if err != nil {
		t.Fatal(err)
	}
	var loaded Snapshot
	if err := json.Unmarshal(data, &loaded); err != nil {
		t.Fatal(err)
	}
	second := refine(loaded, DeltaToggle)
	if len(second.Entries) != 1 || len(second.Candidates) != 1 || second.Candidates[0].ToggleMask != 32 || second.Candidates[0].Offset != 0 {
		t.Fatalf("expected only Bit 5: %+v", second)
	}
	hold[0] = 0
	restored := refine(second, DeltaInitial)
	if len(restored.Candidates) != 1 || restored.Candidates[0].Value != 0 || len(refine(first, DeltaInitial).Entries) != 1 {
		t.Fatal("must compare against initial raw value, including zero")
	}
	if len(base.Entries) != 3 || base.Entries[0].Raw != 0 || base.Entries[0].ToggleMask != 0 {
		t.Fatal("baseline mutated")
	}
}
