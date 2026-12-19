package export

import (
	"strings"
	"testing"

	"modbus-ai-studio/internal/modbus"
	"modbus-ai-studio/internal/points"
)

func TestMappingMergedBits(t *testing.T) {
	a, b := register("bit1", 0, modbus.TypeBool), register("bit7", 0, modbus.TypeBool)
	i, j := 1, 7
	a.Bit, b.Bit = &i, &j
	r := Generate([]points.Point{b, register("reg_4x_0", 2, modbus.TypeUint16), a}, Telegraf, local)
	if r.Blocked() || len(r.Mapping) != 3 || r.Mapping[0].Field != "reg_4x_0_0" ||
		r.Mapping[1].Field != r.Mapping[0].Field || r.Mapping[2].Field != "reg_4x_0" ||
		!strings.Contains(string(r.MappingCSV()), "40001#7,bit7,reg_4x_0_0") {
		t.Fatal(r.Mapping, r.Issues)
	}
}
