package export

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"modbus-ai-studio/internal/modbus"
	"modbus-ai-studio/internal/points"
)

var local = ExportProfile{Address: "127.0.0.1:15029", SlaveID: 7}

func register(name string, off uint16, kind modbus.DataType) points.Point {
	return points.Point{Area: modbus.AreaHoldingRegisters, Name: name, Offset: off, Type: kind, Scale: 1}
}
func TestPreflight(t *testing.T) {
	a := register("x", 0, modbus.TypeUint32)
	b := register("y", 1, modbus.TypeUint16)
	for _, pts := range [][]points.Point{nil, {a, b}, {b, a}, {a, a}, {register("z", 65535, modbus.TypeUint32)}} {
		if !Generate(pts, Telegraf, local).Blocked() {
			t.Fatal(pts)
		}
	}
	b.Offset = 2
	b.Name = "x"
	c := register("", 3, modbus.TypeInt16)
	pts := []points.Point{a, b, c}
	if len(Preflight(pts, Telegraf)) != 2 {
		t.Fatal(Preflight(pts, Telegraf))
	}
	r := Generate(pts, Telegraf, local)
	if !bytes.Contains(r.Data, []byte("x_2")) || !bytes.Contains(r.Data, []byte("point_4x_3")) || pts[1].Name != "x" {
		t.Fatal(string(r.Data))
	}
	if !Generate(pts, NodeRED, ExportProfile{Address: "invalid"}).Blocked() {
		t.Fatal("invalid endpoint accepted")
	}
}

func TestTypesAndOrders(t *testing.T) {
	for _, kind := range []modbus.DataType{modbus.TypeInt16, modbus.TypeUint16, modbus.TypeInt32, modbus.TypeUint32, modbus.TypeInt64, modbus.TypeUint64, modbus.TypeFloat32, modbus.TypeFloat64} {
		for _, order := range kind.Orders() {
			p := register("temp", 12, kind)
			p.Order = order
			p.Scale = 0.125
			for _, target := range []TargetPlatform{Telegraf, NodeRED, ViSCADA} {
				r := Generate([]points.Point{p}, target, local)
				if r.Blocked() || len(r.Data) == 0 || r.Blocks != 1 {
					t.Fatal(kind, order, target, r.Issues)
				}
				if target == Telegraf {
					want := order
					if !strings.Contains(string(r.Data), fmt.Sprintf("byte_order = %q", want)) || !strings.Contains(string(r.Data), "scale = 0.125") {
						t.Fatal(string(r.Data))
					}
				}
			}
		}
	}
}

func TestBitStringAndCSV(t *testing.T) {
	a, b := register("开,关", 0, modbus.TypeBool), register("泵", 0, modbus.TypeBool)
	i, j := 1, 7
	a.Bit, b.Bit = &i, &j
	a.RW = true
	a.Enum = map[int]string{1: "开", 0: "关"}
	c := register("123号", 1, points.TypeString)
	c.Len, c.Order = 5, modbus.OrderBA
	pts := []points.Point{b, c, a}
	r := Generate(pts, Telegraf, ExportProfile{Mode: "rtu", Address: "/dev/ttyUSB0"})
	text := string(r.Data)
	if strings.Count(text, "UINT16") != 1 || !strings.Contains(text, "0#7") || !strings.Contains(text, "address = [1,2,3]") || !strings.Contains(text, "file:///dev/ttyUSB0") {
		t.Fatal(text, r.Issues)
	}
	data := string(Generate(pts, ViSCADA, ExportProfile{}).Data)
	rows, err := csv.NewReader(strings.NewReader(strings.TrimPrefix(data, "\uFEFF"))).ReadAll()
	if !strings.HasPrefix(data, "\uFEFF") || err != nil || len(rows) != 4 || len(rows[0]) != 14 || rows[1][4] != "40001" || rows[1][7] != "1" || rows[1][10] != "RW" || rows[1][13] != "0:关;1:开" || rows[1][1] == rows[2][1] || rows[3][5] != "STRING[5]" {
		t.Fatal(data, err)
	}
}
func TestFlowBlocks(t *testing.T) {
	var pts []points.Point
	for i := range 119 {
		pts = append(pts, register(fmt.Sprint(i), uint16(i), modbus.TypeUint16))
	}
	pts = append(pts, register("wide", 119, modbus.TypeFloat32), register("gap", 122, modbus.TypeUint16))
	for _, area := range []modbus.Area{modbus.AreaCoils, modbus.AreaDiscreteInputs, modbus.AreaInputRegisters} {
		p := register("area"+area.Prefix(), 0, modbus.TypeUint16)
		p.Area = area
		pts = append(pts, p)
	}
	r := Generate(pts, NodeRED, local)
	if r.Blocks != 6 || !bytes.Equal(r.Data, Generate(pts, NodeRED, local).Data) {
		t.Fatal(r.Blocks, r.Issues)
	}
	var nodes []node
	if err := json.Unmarshal(r.Data, &nodes); err != nil || len(nodes) != 26 {
		t.Fatal(err, len(nodes))
	}
	ids := map[any]bool{}
	for _, n := range nodes {
		if ids[n["id"]] {
			t.Fatal("duplicate id")
		}
		ids[n["id"]] = true
		if n["type"] == "inject" {
			var p struct{ FC, Address, Quantity, UnitID int }
			if err := json.Unmarshal([]byte(n["payload"].(string)), &p); err != nil || p.FC < 1 || p.FC > 4 || p.UnitID != 7 || p.Quantity > 120 || p.Address == 119 && p.Quantity != 2 {
				t.Fatal(err, p)
			}
		}
	}
}

func TestTelegrafScaleAndSafety(t *testing.T) {
	p := register("a", 0, modbus.TypeUint32)
	if text := string(Generate([]points.Point{p}, Telegraf, local).Data); !strings.Contains(text, "scale = 1.0") || !strings.Contains(text, "UINT32") {
		t.Fatal(text)
	}
	p.Scale = 0.01
	if text := string(Generate([]points.Point{p}, Telegraf, local).Data); !strings.Contains(text, "UFIXED") {
		t.Fatal(text)
	}
	p.Name = "=1+2"
	if !Generate([]points.Point{p}, ViSCADA, local).Blocked() {
		t.Fatal("unsafe CSV")
	}
	p.Type = "unknown"
	if !Generate([]points.Point{p}, NodeRED, local).Blocked() {
		t.Fatal("unknown type")
	}
}
