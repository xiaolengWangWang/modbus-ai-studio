package ui

import (
	"testing"

	"fyne.io/fyne/v2/test"

	"modbus-ai-studio/internal/modbus"
)

func TestRegSearchWindowMenuAndGuards(t *testing.T) {
	ws := openWS(t, test.NewTempApp(t), false)
	locked(func() {
		// Opening via Debug menu must present a standalone resizable tool window.
		menuAction(t, ws, "搜索站号与寄存器…")()
		if ws.regSearch == nil || ws.regSearch.win == nil {
			t.Fatal("expected standalone regsearch window")
		}
		root := ws.regSearch.win.Content()
		for _, label := range []string{
			"仅搜站号", "开始搜索", "断点续扫", "立刻找变化点", "二次筛选…",
			"全量点位", "无点表快搜", "增大", "减小", "保持不变", "同一位翻转", "回到初值", "撤销上轮", "全选当前", "取消勾选",
			"新建读取窗口", "批量新建窗口", "导入为点表…",
			"导出结果 CSV", "导出报告 MD", "导出快照 JSON", "复制结果",
		} {
			if len(findButtons(root, label)) == 0 {
				t.Fatalf("regsearch window missing expected button %q", label)
			}
		}

		// Re-opening while open must reuse the same standalone window instance.
		firstWin := ws.regSearch.win
		ws.openRegSearchDialog(7)
		if ws.regSearch.win != firstWin {
			t.Fatal("expected openRegSearchDialog to reuse existing standalone window")
		}
		ws.regSearch.win.Close()
		if ws.regSearch != nil {
			t.Fatal("expected ws.regSearch cleared after window close")
		}

		// Opening while another scan is running must be rejected with an error dialog on ws.win.
		ws.scanRunning = true
		ws.openRegSearchDialog(1)
		if ws.regSearch != nil {
			t.Fatal("standalone regsearch window should not open while scanRunning is true")
		}
		top := ws.win.Canvas().Overlays().Top()
		if top == nil {
			t.Fatal("expected busy error dialog when scanRunning is true")
		}
		ws.scanRunning = false
		clearOverlays(ws)
	})

	if dataTypeToKind(modbus.TypeFloat32) != kindFloat32 ||
		dataTypeToKind(modbus.DataType("STRING")) != kindASCII ||
		dataTypeToKind(modbus.DataType("HEX")) != kindHex {
		t.Fatal("unexpected dataTypeToKind mapping")
	}
}
