package ui

import (
	"strings"
	"testing"
	"time"

	"fyne.io/fyne/v2/test"

	"modbus-ai-studio/internal/modbus"
)

// 寄存器里的位点（40353 是示例里的运行模式，值为 1）：名称列写“自动位 等 2 个位”，值列列出各位，
// 解析面板逐位列出；写入时选位，只改这一位，用 FC06 写回整个寄存器。
func TestBitPointsInReadWindow(t *testing.T) {
	imp, err := parsePointsFile("位点.csv", []byte("地址,名称,类型,读写,枚举\n"+
		"40353#0,自动位,BOOL,R,0=手动;1=自动\n"+
		"40353#1,测试位,BOOL,RW,\n"))
	if err != nil {
		t.Fatal(err)
	}
	ws := openWS(t, test.NewTempApp(t), true)
	waitFor(t, 5*time.Second, "示例读到数据", func() bool { return hasData(ws.windows[0]) })
	var w *readWindow
	locked(func() {
		for len(ws.windows) > 0 {
			ws.removeWindow(ws.windows[0])
		}
		ws.applyImport(imp)
		w = ws.windows[0]
	})
	waitFor(t, 5*time.Second, "读出位点", func() bool { return hasData(w) })
	locked(func() {
		if got, _ := w.valueText(0); got != "自动位=1 自动 · 测试位=0" {
			t.Errorf("值列：%q", got)
		}
		for k, c := range w.cols {
			if c == colName {
				cl := unwrap(w.table.CreateCell()).(*cell)
				w.updateCell(w.cellOf(0, k), cl)
				if cl.Text != "自动位 等 2 个位" {
					t.Errorf("名称列：%q", cl.Text)
				}
			}
		}
		w.selectCell(w.cellOf(0, 1), 0)
		var insight []string
		for _, r := range registerInsight(w) {
			insight = append(insight, r.Name+" "+r.Meaning)
		}
		text := strings.Join(insight, "\n")
		if !strings.Contains(text, "位 0 自动位 = 1 自动 · 只读") || !strings.Contains(text, "位 1 测试位 = 0 · 可写") {
			t.Errorf("解析面板应逐位列出：\n%s", text)
		}
		if !w.canWrite() {
			t.Fatal("有可写位点的寄存器应能写")
		}
		clearOverlays(ws)
		ws.showWrite(w)
		if text := overlayText(ws); !strings.Contains(text, "按位写入 40353") || !strings.Contains(text, "#1 测试位（当前 0）") ||
			!strings.Contains(text, "第 1 位 = 1：先读整个寄存器") {
			t.Fatalf("按位写入对话框：%s", text)
		}
		pressButton(t, ws, "确认写入")
	})
	waitFor(t, 5*time.Second, "写入结果", func() bool {
		return strings.Contains(overlayText(ws), "写回：40353 = 0x0003（只改第 1 位，原来 0x0001）")
	})
	waitFor(t, 5*time.Second, "写入后读出", func() bool { v, _ := w.valueText(0); return v == "自动位=1 自动 · 测试位=1" })
}

// 报文解析里有位点的寄存器顺带写出各位的值。
func TestBitPointsInPacketDecode(t *testing.T) {
	imp, err := parsePointsFile("位点.csv", []byte("地址,名称,类型,枚举\n40353#0,自动位,BOOL,0=手动;1=自动\n40353#1,测试位,BOOL,\n"))
	if err != nil {
		t.Fatal(err)
	}
	rows := describePDUOnly(modbus.DirRX, []byte{0x03, 0x01, 0x60, 0x00, 0x01}, []byte{0x03, 0x02, 0x00, 0x01}, newPointTable(imp.Points))
	var all []string
	for _, r := range rows {
		all = append(all, r.Name+" "+r.Meaning)
	}
	if text := strings.Join(all, "\n"); !strings.Contains(text, "40353") || !strings.Contains(text, "自动位=1 自动 · 测试位=0") {
		t.Errorf("报文解析应写出各位：\n%s", text)
	}
}
