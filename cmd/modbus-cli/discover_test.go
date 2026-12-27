package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"modbus-ai-studio/internal/modbus"
)

func TestDiscoverTwoStageFilterAndRefine(t *testing.T) {
	addr, st := simulate(t)
	st.SetRegisters(modbus.AreaHoldingRegisters, 0, []uint16{0, 1234, 0, 0})
	if err := st.SetValue(modbus.AreaHoldingRegisters, 4, modbus.TypeFloat32, modbus.OrderCDAB, 23.51); err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	snapPath := filepath.Join(dir, "discover.json")
	csvPath := filepath.Join(dir, "draft.csv")

	// Stage 1 (slave scan 1..2) -> Stage 2 (40001:10) with default nonzero filter.
	v, code := jsonCLI(t, "-target", addr, "-timeout", "100ms",
		"discover", "-from", "1", "-to", "2", "-areas", "3", "-range", "40001:10",
		"-filter", "nonzero", "-save", snapPath, "-csv", csvPath)
	if code != 0 || v["ok"] != true {
		t.Fatalf("discover failed: code=%d out=%v", code, v)
	}
	hits, _ := v["slaveHits"].([]any)
	if len(hits) != 1 {
		t.Fatalf("expected 1 slave hit, got %v", hits)
	}
	entries, _ := v["entries"].([]any)
	if len(entries) != 3 { // offset 1 (1234) + offsets 4,5 (FLOAT32 23.5)
		t.Fatalf("expected 3 nonzero entries, got %d (%v)", len(entries), entries)
	}
	csvData, err := os.ReadFile(csvPath)
	if err != nil || !strings.Contains(string(csvData), "40002") {
		t.Fatalf("draft csv missing expected row: err=%v data=%q", err, string(csvData))
	}

	// Offline view switching to usable should show all 10 readable registers without connecting.
	vUsable, code := jsonCLI(t, "discover", "-view", snapPath, "-filter", "usable")
	if code != 0 || vUsable["ok"] != true {
		t.Fatalf("discover -view failed: code=%d out=%v", code, vUsable)
	}
	usableEntries, _ := vUsable["entries"].([]any)
	if len(usableEntries) != 10 {
		t.Fatalf("expected 10 usable entries offline, got %d", len(usableEntries))
	}

	// Modify offset 1 upward and run Refine -delta inc.
	st.SetRegisters(modbus.AreaHoldingRegisters, 1, []uint16{1500})
	vRef, code := jsonCLI(t, "-target", addr, "-timeout", "200ms",
		"discover", "-refine", snapPath, "-filter", "nonzero", "-delta", "inc")
	if code != 0 || vRef["ok"] != true {
		t.Fatalf("discover -refine failed: code=%d out=%v", code, vRef)
	}
	refCands, _ := vRef["candidates"].([]any)
	if len(refCands) != 1 {
		t.Fatalf("expected 1 increased candidate after refine, got %d (%v)", len(refCands), refCands)
	}

	// Broadcast slave 0 must be rejected.
	_, badCode := jsonCLI(t, "-target", addr, "discover", "-slaves", "0")
	if badCode == 0 {
		t.Fatal("expected -slaves 0 to fail")
	}

	// Invalid strategy, odd hex, and invalid refine delta must fail upfront without connecting.
	for _, tc := range [][]string{
		{"discover", "-from", "1", "-to", "2", "-full", "-strategy", "bogus"},
		{"discover", "-from", "1", "-to", "2", "-hex", "ABC"},
		{"discover", "-refine", snapPath, "-delta", "bogus"},
	} {
		if _, c := jsonCLI(t, tc...); c == 0 {
			t.Fatalf("expected %v to fail upfront", tc)
		}
	}
}
