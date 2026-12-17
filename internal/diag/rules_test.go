package diag

import (
	"math"
	"strings"
	"testing"
	"time"
)

func TestEvaluatePointRulesExceptionsAndQuality(t *testing.T) {
	key := PointKey{SlaveID: 1, Area: "holding", Offset: 10, Name: "一网供温"}

	ex02 := EvaluatePointRules(PointDiagnosticInput{
		Key:           key,
		ExceptionCode: 0x02,
		HasException:  true,
		PacketID:      77,
	})
	if len(ex02) != 1 || ex02[0].RuleID != "MODBUS_EX_02" || ex02[0].Severity != SeverityError {
		t.Fatalf("expected MODBUS_EX_02 error finding, got %+v", ex02)
	}

	crcErr := EvaluatePointRules(PointDiagnosticInput{
		Key:         key,
		Quality:     "crc_mismatch",
		CurrRawRegs: []uint16{0x0102, 0x0304},
	})
	if len(crcErr) != 1 || crcErr[0].RuleID != "FRAME_CHECKSUM_ERR" {
		t.Fatalf("expected FRAME_CHECKSUM_ERR finding, got %+v", crcErr)
	}

	timeoutErr := EvaluatePointRules(PointDiagnosticInput{
		Key:     key,
		Quality: "timeout",
	})
	if len(timeoutErr) != 1 || timeoutErr[0].RuleID != "REQUEST_TIMEOUT" {
		t.Fatalf("expected REQUEST_TIMEOUT finding, got %+v", timeoutErr)
	}
}

func TestEvaluatePointRulesFloat32EndianRangeAndZeroDrop(t *testing.T) {
	key := PointKey{SlaveID: 1, Area: "holding", Offset: 100, Name: "流量计瞬时流量"}

	// Encode 25.5 (float32) into big-endian bytes, then swap words to simulate CDAB / DCBA mismatch.
	bits := math.Float32bits(25.5)
	hiWord := uint16(bits >> 16)
	loWord := uint16(bits)

	endianFindings := EvaluatePointRules(PointDiagnosticInput{
		Key:         key,
		DataType:    "FLOAT32",
		Endian:      "ABCD", // Swapped words (loWord first) makes ABCD ~1e-38 or denormal/unreasonable
		CurrRawRegs: []uint16{loWord, hiWord},
	})
	hasEndianRule := false
	for _, f := range endianFindings {
		if f.RuleID == "FLOAT32_ENDIAN_SUSPECT" {
			hasEndianRule = true
			if !strings.Contains(f.Evidence, "25.5") {
				t.Fatalf("expected reasonable candidate 25.5 in evidence, got %q", f.Evidence)
			}
		}
	}
	if !hasEndianRule {
		t.Fatalf("expected FLOAT32_ENDIAN_SUSPECT finding, got %+v", endianFindings)
	}

	// Range violation + sudden drop to zero
	rangeAndDrop := EvaluatePointRules(PointDiagnosticInput{
		Key:         key,
		DataType:    "FLOAT32",
		Endian:      "ABCD",
		Unit:        "t/h",
		HasMin:      true,
		MinVal:      5.0,
		HasMax:      true,
		MaxVal:      100.0,
		HasPrevNum:  true,
		PrevNumeric: 42.0,
		HasCurrNum:  true,
		CurrNumeric: 0.0,
	})
	var ids []string
	for _, f := range rangeAndDrop {
		ids = append(ids, f.RuleID)
	}
	if len(ids) != 2 || ids[0] != "VALUE_BELOW_MIN" || ids[1] != "SUDDEN_DROP_TO_ZERO" {
		t.Fatalf("expected VALUE_BELOW_MIN and SUDDEN_DROP_TO_ZERO, got %+v", rangeAndDrop)
	}
}

func TestBuildDiagnosticBundleAndPromptFormatting(t *testing.T) {
	t0 := time.Date(2026, 12, 17, 16, 0, 0, 0, time.UTC)
	tracker := NewChangeTracker(ChangeTrackerOptions{DecayDuration: 3 * time.Second})
	key := PointKey{SlaveID: 1, Area: "holding", Offset: 20, Name: "换热站供温"}

	tracker.Observe(PointSample{
		Key:          key,
		RawRegs:      []uint16{0x01C2},
		ScaledText:   "45.0",
		NumericValue: 45.0,
		HasNumeric:   true,
		PacketID:     10,
		ObservedAt:   t0,
	})
	tracker.Observe(PointSample{
		Key:          key,
		RawRegs:      []uint16{0x0384},
		ScaledText:   "90.0",
		NumericValue: 90.0,
		HasNumeric:   true,
		PacketID:     15,
		ObservedAt:   t0.Add(time.Second),
	})

	provider := PacketContextFunc(func(packetID int64, radius int) ([]PacketFrame, error) {
		if packetID != 15 || radius != 2 {
			t.Fatalf("unexpected packet query args: id=%d radius=%d", packetID, radius)
		}
		return []PacketFrame{
			{ID: 14, Timestamp: t0.Add(900 * time.Millisecond), Direction: "TX", RawHex: "00 0F 00 00 00 06 01 03 00 14 00 02", Summary: "读保持寄存器"},
			{ID: 15, Timestamp: t0.Add(time.Second), Direction: "RX", RawHex: "00 0F 00 00 00 07 01 03 04 03 84 00 00", Summary: "正常响应"},
		}, nil
	})

	bundle := BuildDiagnosticBundle(BundleBuildInput{
		Point: SnapshotItem{
			Key:          key,
			DataType:     "UINT16",
			Endian:       "AB",
			Scale:        0.1,
			Unit:         "℃",
			RawRegs:      []uint16{0x0384},
			ScaledText:   "90.0",
			NumericValue: 90.0,
			HasNumeric:   true,
			Quality:      "ok",
			PacketID:     15,
		},
		RuleInput: PointDiagnosticInput{
			HasMax:      true,
			MaxVal:      80.0,
			HasCurrNum:  true,
			CurrNumeric: 90.0,
		},
		Tracker:       tracker,
		HistoryLimit:  3,
		ContextRadius: 2,
		Packets:       provider,
		GeneratedAt:   t0.Add(2 * time.Second),
	})

	if len(bundle.RuleFindings) != 1 || bundle.RuleFindings[0].RuleID != "VALUE_ABOVE_MAX" {
		t.Fatalf("expected VALUE_ABOVE_MAX finding in bundle, got %+v", bundle.RuleFindings)
	}
	if len(bundle.RecentChanges) != 1 || bundle.RecentChanges[0].PacketID != 15 {
		t.Fatalf("expected 1 recent change with PacketID=15, got %+v", bundle.RecentChanges)
	}
	if len(bundle.ContextFrames) != 2 || bundle.ContextFrames[1].ID != 15 {
		t.Fatalf("expected 2 context frames, got %+v", bundle.ContextFrames)
	}

	prompt := bundle.FormatPromptContext()
	for _, needle := range []string{"换热站供温", "VALUE_ABOVE_MAX", "90.0", "00 0F 00 00 00 07 01 03 04 03 84 00 00"} {
		if !strings.Contains(prompt, needle) {
			t.Fatalf("expected prompt context to contain %q, got:\n%s", needle, prompt)
		}
	}
}
