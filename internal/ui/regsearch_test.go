package ui

import (
	"testing"

	"fyne.io/fyne/v2/test"

	"modbus-ai-studio/internal/modbus"
)

func TestRegSearchDialogMenuAndGuards(t *testing.T) {
	ws := openWS(t, test.NewTempApp(t), false)
	locked(func() {
		// Opening via Debug menu must present the wizard dialog.
		menuAction(t, ws, "搜索站号与寄存器…")()
		top := ws.win.Canvas().Overlays().Top()
		if top == nil {
			t.Fatal("expected regsearch dialog overlay")
		}
		if len(findButtons(top, "开始搜索")) == 0 ||
			len(findButtons(top, "新建读取窗口")) == 0 ||
			len(findButtons(top, "导出结果 CSV")) == 0 ||
			len(findButtons(top, "导出报告 MD")) == 0 ||
			len(findButtons(top, "导出快照 JSON")) == 0 ||
			len(findButtons(top, "复制结果")) == 0 {
			t.Fatal("regsearch dialog missing expected action or export buttons")
		}
		clearOverlays(ws)

		// Opening while scanRunning is active must be rejected with an error dialog (not a second wizard).
		ws.scanRunning = true
		ws.openRegSearchDialog(1)
		top = ws.win.Canvas().Overlays().Top()
		if top == nil {
			t.Fatal("expected busy error dialog when scanRunning is true")
		}
		if len(findButtons(top, "开始搜索")) != 0 {
			t.Fatal("second regsearch wizard opened while scanRunning was true")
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
