package points

import (
	"strings"
	"testing"

	"modbus-ai-studio/internal/modbus"
)

// 寄存器里的位点：4x0001#3、一格里写 4x0001#3:BOOL、40001.3 三种写法都认；同一个寄存器上可以有 16 个位点。
func TestBitPoints(t *testing.T) {
	imp, err := ParseRows([][]string{
		{"地址", "名称", "类型", "读写", "枚举"},
		{"4x0001#0", "运行", "BOOL", "RW", "0=停止;1=运行"},
		{"4x0001#1:BOOL", "故障", "", "", ""},
		{"40001.2", "远程", "", "", ""},
		{"40001#15", "备用", "BOOL", "", ""},
		{"30005#3", "输入位", "BOOL", "", ""},
		{"40002", "温度", "INT16", "", ""},
		{"40003.0", "压力", "UINT16", "", ""}, // Excel 里的 40003.0 还是普通地址
	})
	if err != nil {
		t.Fatal(err)
	}
	refs := []string{}
	for _, p := range imp.Points {
		refs = append(refs, p.Ref()+" "+string(p.Type))
	}
	if got := strings.Join(refs, ", "); got != "40001#0 BOOL, 40001#1 BOOL, 40001#2 BOOL, 40001#15 BOOL, 30005#3 BOOL, 40002 INT16, 40003 UINT16" {
		t.Fatalf("解析出 %s", got)
	}
	tb := NewTable(imp.Points)
	if bits := tb.Bits(modbus.AreaHoldingRegisters, 0); len(bits) != 4 || bits[0].Name != "运行" || bits[3].Name != "备用" {
		t.Errorf("40001 上应有 4 个位点：%v", bits)
	}
	if _, ok := tb.Get(modbus.AreaHoldingRegisters, 0); ok {
		t.Error("40001 只有位点，没有整寄存器的点")
	}
	if list := tb.List(); list[0].Ref() != "30005#3" || list[1].Ref() != "40001#0" || list[4].Ref() != "40001#15" {
		t.Errorf("排序：%v", list)
	}
	run := imp.Points[0]
	if !run.RW || run.Regs() != 1 {
		t.Errorf("运行应可写、占 1 个寄存器：%+v", run)
	}
	for reg, want := range map[uint16]string{0x0001: "1 运行", 0x8000: "0 停止", 0xFFFE: "0 停止"} {
		if text, _, err := run.Text([]uint16{reg}); err != nil || text != want {
			t.Errorf("0x%04X 第 0 位应显示 %q，实际 %q %v", reg, want, text, err)
		}
	}
	if v, _, _ := imp.Points[3].Value([]uint16{0x8000}); v != 1 {
		t.Errorf("0x8000 第 15 位应为 1，实际 %v", v)
	}
}

// 平台导出的设备属性表：属性标识 4x0001#0:BOOL。
func TestBitPointsInAttrTable(t *testing.T) {
	imp, err := ParseRows([][]string{
		{"属性标识", "属性名称", "读写模式", "单位", "计算公式", "数据类型", "模式"},
		{"4x0001#0:BOOL", "运行", "2", "", "", "6", "0"},
		{"4x0001#15:BOOL", "备用", "1", "", "", "6", "0"},
		{"4x0002:REAL", "温度", "1", "℃", "", "2", "0"},
	})
	if err != nil || len(imp.Points) != 3 || len(imp.Skipped) != 0 {
		t.Fatalf("应导入 3 个点：%v %v", imp.Skipped, err)
	}
	if imp.Points[0].Ref() != "40001#0" || !imp.Points[0].RW || imp.Points[1].Ref() != "40001#15" {
		t.Errorf("位点：%+v %+v", imp.Points[0], imp.Points[1])
	}
}

// 位点和整寄存器的点不能占同一个寄存器，同一位不能定义两次；只有 BOOL 能写位号；输入寄存器的位只能读。
func TestBitPointErrors(t *testing.T) {
	for name, rows := range map[string][][]string{
		"位点后又有整寄存器": {{"40001#0", "运行", "BOOL"}, {"40001", "状态字", "UINT16"}},
		"整寄存器后又有位点": {{"40001", "状态字", "UINT16"}, {"40001#0", "运行", "BOOL"}},
		"32 位点覆盖位点": {{"40002#0", "运行", "BOOL"}, {"40001", "累计", "UINT32"}},
		"同一位两次":     {{"40001#3", "运行", "BOOL"}, {"40001#3", "运行2", "BOOL"}},
		"位号超出":      {{"40001#16", "运行", "BOOL"}},
		"不是 BOOL":   {{"40001#2", "运行", "INT16"}},
		"离散输入带位号":   {{"10001#2", "运行", "BOOL"}},
	} {
		all := append([][]string{{"地址", "名称", "类型"}}, rows...)
		if _, err := ParseRows(all); err == nil {
			t.Errorf("%s：应报错", name)
		}
	}
	if _, err := ParseRows([][]string{{"地址", "名称", "类型", "读写"}, {"30001#2", "输入位", "BOOL", "RW"}}); err == nil {
		t.Error("输入寄存器的位不能写")
	}
	// 平台属性表里 0x 是线圈区；本程序的点表里 0x 是十六进制 Offset，0x0010#3 是 40017 的第 3 位
	imp, _ := ParseRows([][]string{{"属性标识", "属性名称", "数据类型"}, {"0x0001#2:BOOL", "线圈位", "6"}, {"4x0001#2:BOOL", "运行", "6"}})
	if len(imp.Points) != 1 || len(imp.Skipped) != 1 || !strings.Contains(imp.Skipped[0], "线圈本身就是位") {
		t.Errorf("属性表里线圈带位号应跳过：%v", imp.Skipped)
	}
	if imp, err := ParseRows([][]string{{"地址", "名称", "类型"}, {"0x0010#3", "运行", "BOOL"}}); err != nil || imp.Points[0].Ref() != "40017#3" {
		t.Errorf("0x0010#3 应是 40017#3：%v %v", imp.Points, err)
	}
}
