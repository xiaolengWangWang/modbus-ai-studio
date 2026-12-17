package points

import "testing"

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
