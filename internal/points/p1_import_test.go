package points

import (
	"testing"

	"modbus-ai-studio/internal/modbus"
)

func TestResolveHeaderColumnsAliasesAndNormalization(t *testing.T) {
	headers := []string{
		"点位名称（中文）",
		"寄存器地址",
		"Data_Type",
		"高低字序",
		"变比",
		"工程单位",
		"读写权限",
		"备注说明",
	}

	res := ResolveHeaderColumns(headers, nil)
	if len(res.MissingRequired) != 0 {
		t.Fatalf("expected no missing required slots, got %v", res.MissingRequired)
	}

	want := map[ImportFieldSlot]int{
		SlotName:    0,
		SlotAddress: 1,
		SlotType:    2,
		SlotEndian:  3,
		SlotScale:   4,
		SlotUnit:    5,
		SlotAccess:  6,
	}
	for slot, idx := range want {
		if got, ok := res.ColumnIndex[slot]; !ok || got != idx {
			t.Fatalf("slot %s = (%d, %v), want %d", slot, got, ok, idx)
		}
	}
	if len(res.UnmappedHeaders) != 1 || res.UnmappedHeaders[0] != "备注说明" {
		t.Fatalf("unexpected unmapped headers: %v", res.UnmappedHeaders)
	}
}

func TestResolveHeaderColumnsMissingAndManualOverride(t *testing.T) {
	headers := []string{"列A", "寄存器地址", "类型", "偏移量"}

	autoRes := ResolveHeaderColumns(headers, nil)
	if len(autoRes.MissingRequired) != 1 || autoRes.MissingRequired[0] != SlotName {
		t.Fatalf("expected missing SlotName, got %v", autoRes.MissingRequired)
	}
	if cols := autoRes.AmbiguousSlots[SlotAddress]; len(cols) != 2 {
		t.Fatalf("expected ambiguous SlotAddress with 2 hits, got %v", cols)
	}

	fixedRes := ResolveHeaderColumns(headers, map[ImportFieldSlot]int{
		SlotName:    0,
		SlotAddress: 3,
	})
	if len(fixedRes.MissingRequired) != 0 {
		t.Fatalf("expected no missing slots after manual override, got %v", fixedRes.MissingRequired)
	}
	if fixedRes.ColumnIndex[SlotName] != 0 || fixedRes.ColumnIndex[SlotAddress] != 3 {
		t.Fatalf("unexpected manual column index mapping: %+v", fixedRes.ColumnIndex)
	}
	if _, stillAmbiguous := fixedRes.AmbiguousSlots[SlotAddress]; stillAmbiguous {
		t.Fatal("manual override must clear ambiguity for overridden slot")
	}
}

func TestInferPointDefaults(t *testing.T) {
	in := ImportPointDraft{
		Name:     "一网供温",
		Address:  "40001",
		DataType: "FLOAT32",
	}

	out := InferPointDefaults(in)
	if out.Scale != 1 || !out.HasScale {
		t.Fatalf("expected default scale 1, got %v (hasScale=%v)", out.Scale, out.HasScale)
	}
	if out.Endian != "ABCD" {
		t.Fatalf("expected default endian ABCD for FLOAT32, got %q", out.Endian)
	}
	if out.Access != "RO" {
		t.Fatalf("expected default access RO, got %q", out.Access)
	}
	if len(out.InferredFields) != 3 {
		t.Fatalf("expected 3 inferred fields, got %v", out.InferredFields)
	}

	rw := InferPointDefaults(ImportPointDraft{
		Name:     "设定温度",
		Address:  "40010",
		DataType: "UINT16",
		Scale:    0.1,
		HasScale: true,
		Access:   "读写",
	})
	if rw.Access != "RW" || rw.Endian != "" || len(rw.InferredFields) != 0 {
		t.Fatalf("unexpected explicit point inference result: %+v", rw)
	}
}

func TestApplyImportStrategyAppendReplaceNewWindow(t *testing.T) {
	existing := []ImportPointDraft{
		{Name: "一网供温", Address: "40001", DataType: "FLOAT32", Scale: 1, HasScale: true},
		{Name: "一网回温", Address: "40003", DataType: "FLOAT32", Scale: 1, HasScale: true},
	}
	incoming := []ImportPointDraft{
		{Name: "一网供温", Address: "40001", DataType: "FLOAT32", Scale: 0.1, HasScale: true},
		{Name: "补水压力", Address: "40005", DataType: "UINT16", Scale: 0.01, HasScale: true},
	}

	appended, err := ApplyImportStrategy(existing, incoming, ImportStrategyAppend)
	if err != nil {
		t.Fatalf("append strategy failed: %v", err)
	}
	if len(appended.Points) != 4 || appended.Added != 2 || appended.Kept != 2 || appended.CreateNewWindow {
		t.Fatalf("unexpected append result: %+v", appended)
	}

	replaced, err := ApplyImportStrategy(existing, incoming, ImportStrategyReplace)
	if err != nil {
		t.Fatalf("replace strategy failed: %v", err)
	}
	if len(replaced.Points) != 3 || replaced.Replaced != 1 || replaced.Added != 1 || replaced.Kept != 1 {
		t.Fatalf("unexpected replace result: %+v", replaced)
	}
	if replaced.Points[0].Scale != 0.1 {
		t.Fatalf("expected replaced point scale 0.1, got %v", replaced.Points[0].Scale)
	}
	// Ensure original existing slice was not mutated.
	if existing[0].Scale != 1 {
		t.Fatalf("existing slice must not be mutated, got scale %v", existing[0].Scale)
	}

	newWin, err := ApplyImportStrategy(existing, incoming, ImportStrategyNewWindow)
	if err != nil {
		t.Fatalf("new_window strategy failed: %v", err)
	}
	if !newWin.CreateNewWindow || len(newWin.Points) != 2 || newWin.Added != 2 || newWin.Kept != 2 {
		t.Fatalf("unexpected new_window result: %+v", newWin)
	}

	if _, err := ApplyImportStrategy(existing, incoming, ImportStrategy("invalid")); err == nil {
		t.Fatal("expected error for unsupported import strategy")
	}
}

func TestMergeTableWithStrategy(t *testing.T) {
	existing := NewTable([]Point{
		{Area: modbus.AreaHoldingRegisters, Offset: 0, Type: modbus.TypeFloat32, Name: "一网供温", Scale: 1},
		{Area: modbus.AreaHoldingRegisters, Offset: 2, Type: modbus.TypeFloat32, Name: "一网回温", Scale: 1},
	})
	incoming := []Point{
		{Area: modbus.AreaHoldingRegisters, Offset: 0, Type: modbus.TypeFloat32, Name: "一网供温(新)", Scale: 0.1},
		{Area: modbus.AreaHoldingRegisters, Offset: 4, Type: modbus.TypeUint16, Name: "补水压力", Scale: 0.01},
	}

	// Replace: fresh table with incoming only
	rep, stats, err := MergeTableWithStrategy(existing, incoming, ImportStrategyReplace)
	if err != nil {
		t.Fatalf("replace failed: %v", err)
	}
	if len(rep) != 2 || stats.Added != 2 || stats.Replaced != 1 || stats.Kept != 0 || stats.CreateNewWindow {
		t.Fatalf("unexpected replace result: len=%d stats=%+v", len(rep), stats)
	}
	if _, ok := rep[Key{Area: modbus.AreaHoldingRegisters, Offset: 2}]; ok {
		t.Fatalf("replace should drop unreferenced existing point")
	}

	// Append: keeps non-overlapping existing points, updates colliding key, does not mutate existing
	app, stats, err := MergeTableWithStrategy(existing, incoming, ImportStrategyAppend)
	if err != nil {
		t.Fatalf("append failed: %v", err)
	}
	if len(app) != 3 || stats.Added != 1 || stats.Replaced != 1 || stats.Kept != 1 || stats.CreateNewWindow {
		t.Fatalf("unexpected append result: len=%d stats=%+v", len(app), stats)
	}
	if got := app[Key{Area: modbus.AreaHoldingRegisters, Offset: 0}]; got.Name != "一网供温(新)" || got.Scale != 0.1 {
		t.Fatalf("append should update colliding key, got %+v", got)
	}
	if _, ok := app[Key{Area: modbus.AreaHoldingRegisters, Offset: 2}]; !ok {
		t.Fatalf("append should preserve non-colliding existing point")
	}
	if got := existing[Key{Area: modbus.AreaHoldingRegisters, Offset: 0}]; got.Name != "一网供温" {
		t.Fatalf("existing table must not be mutated, got %+v", got)
	}

	// NewWindow: returns fresh table + CreateNewWindow=true, leaves existing untouched
	nw, stats, err := MergeTableWithStrategy(existing, incoming, ImportStrategyNewWindow)
	if err != nil {
		t.Fatalf("new_window failed: %v", err)
	}
	if len(nw) != 2 || !stats.CreateNewWindow || stats.Added != 2 || stats.Kept != 2 {
		t.Fatalf("unexpected new_window result: len=%d stats=%+v", len(nw), stats)
	}

	if _, _, err := MergeTableWithStrategy(existing, incoming, ImportStrategy("unknown")); err == nil {
		t.Fatal("expected error for unsupported strategy")
	}
	// Overlap and bit-vs-register collisions must fail without mutating existing.
	if _, _, err := MergeTableWithStrategy(existing, []Point{{Area: modbus.AreaHoldingRegisters, Offset: 1, Type: modbus.TypeUint16, Name: "重叠"}}, ImportStrategyAppend); err == nil {
		t.Fatal("expected overlap error on append")
	}
	bit := 3
	if _, _, err := MergeTableWithStrategy(existing, []Point{{Area: modbus.AreaHoldingRegisters, Offset: 0, Type: modbus.TypeBool, Bit: &bit, Name: "位冲突"}}, ImportStrategyAppend); err == nil {
		t.Fatal("expected bit-vs-register conflict error on append")
	}
	if _, _, err := MergeTableWithStrategy(existing, []Point{
		{Area: modbus.AreaHoldingRegisters, Offset: 0, Type: modbus.TypeFloat32, Name: "A"},
		{Area: modbus.AreaHoldingRegisters, Offset: 1, Type: modbus.TypeUint16, Name: "B"},
	}, ImportStrategyReplace); err == nil {
		t.Fatal("expected overlap error on replace")
	}
}
