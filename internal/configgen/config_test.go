package configgen

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/BurntSushi/toml"
	"modbus-ai-studio/internal/modbus"
	"modbus-ai-studio/internal/points"
)

func sample() ReadSpec {
	return ReadSpec{Target:"192.168.1.100:502",Slave:1,Function:modbus.FuncReadHoldingRegisters,Start:346,Quantity:3,Interval:time.Second,Timeout:time.Second,Points:[]points.Point{
		{Area:modbus.AreaHoldingRegisters,Offset:346,Type:modbus.TypeFloat32,Order:modbus.OrderCDAB,Scale:1},
		{Area:modbus.AreaHoldingRegisters,Offset:348,Type:modbus.TypeUint16,Order:modbus.OrderAB,Scale:0.1},
	}}
}

func TestTelegrafRegisterConfiguration(t *testing.T) {
	b,err:=Telegraf(sample())
	if err!=nil {t.Fatal(err)}
	var parsed map[string]any
	if _,err=toml.Decode(string(b),&parsed);err!=nil {t.Fatal(err)}
	for _,want:=range []string{`slave_id = 1`,`byte_order = "CDAB"`,`data_type = "FLOAT32-IEEE"`,`address = [346, 347]`,`scale = 0.1`,`address = [348]`} {
		if !strings.Contains(string(b),want) {t.Fatalf("missing %s:\n%s",want,b)}
	}
}

func TestNodeREDDisabledReadOnly(t *testing.T) {
	b,err:=NodeRED(sample())
	if err!=nil {t.Fatal(err)}
	var nodes []map[string]any
	if err=json.Unmarshal(b,&nodes);err!=nil {t.Fatal(err)}
	if len(nodes)!=4||nodes[0]["disabled"]!=true||nodes[2]["type"]!="modbus-read"||nodes[2]["adr"]!="346"||nodes[2]["quantity"]!="3"||nodes[2]["server"]!=nodes[1]["id"] {t.Fatalf("invalid flow: %s",b)}
	s:=sample();s.Function=modbus.FuncWriteSingleRegister
	if _,err=NodeRED(s);err==nil {t.Fatal("write flow must not be generated")}
	s=sample();s.Slave=0
	if _,err=Telegraf(s);err==nil {t.Fatal("broadcast read must not be generated")}
	s=sample();s.Points[0].Type=modbus.TypeFloat64
	if _,err=Telegraf(s);err==nil {t.Fatal("unsupported or out-of-range point must not be silently exported")}
}
