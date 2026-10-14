package probe

import (
	"testing"

	"modbus-ai-studio/internal/modbus"
	"modbus-ai-studio/internal/points"
)

// 按点表分段：同一个寄存器上的几个位点只读一次这个寄存器，和后面相接的点合成一段。
func TestPointDefWithBits(t *testing.T) {
	imp, err := points.ParseRows([][]string{
		{"地址", "名称", "类型"},
		{"40001#0", "运行", "BOOL"},
		{"40001#1", "故障", "BOOL"},
		{"40002", "温度", "INT16"},
		{"40003#5", "远程", "BOOL"},
	})
	if err != nil {
		t.Fatal(err)
	}
	d, segs, ok := PointDef(points.NewTable(imp.Points), Def{Slave: 1, Function: modbus.FuncReadHoldingRegisters})
	if !ok || d.Start != 0 || d.Qty != 3 || len(segs) != 1 || segs[0].N != 3 || len(segs[0].Points) != 4 {
		t.Fatalf("应合成一段，读 40001–40003：%+v %+v", d, segs)
	}
}
