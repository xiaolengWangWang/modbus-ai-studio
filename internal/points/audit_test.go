package points

import (
	"modbus-ai-studio/internal/modbus"
	"strings"
	"testing"
)

func TestAuditPrivacyAndBitSharing(t *testing.T) {
	bit1, bit2 := 1, 2
	p := Point{Name: "hidden-one", Area: modbus.AreaHoldingRegisters, Type: modbus.TypeBool, Scale: 1, Bit: &bit1}
	q := p
	q.Name = "hidden-two"
	q.Bit = &bit2
	if a := AuditTable([]Point{p, q}); a.Issues != 0 {
		t.Fatal(a)
	}
	r := Point{Name: "hidden-three", Area: modbus.AreaHoldingRegisters, Type: modbus.TypeFloat32, Scale: 1}
	s := r
	s.Offset = 65535
	s.Area = modbus.AreaInputRegisters
	s.RW = true
	a := AuditTable([]Point{p, q, r, s}).String()
	for _, want := range []string{"重叠", "越界", "只读区", "同名"} {
		if !strings.Contains(a, want) {
			t.Fatal(a)
		}
	}
	if strings.Contains(a, "hidden") {
		t.Fatal(a)
	}
}
