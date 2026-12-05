package ui

import (
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
)

// The wide-screen rail must never reduce the reading area at compact sizes.
func TestWorkspaceNavigationResponsive(t *testing.T) {
	ws := openWS(t, test.NewTempApp(t), false)
	locked(func() {
		ws.win.Resize(fyne.NewSize(1440, 900))
		n := ws.navigation
		if !n.root.Visible() {
			t.Fatal("wide workspace should show tool navigation")
		}
		if n.root.Position().X+n.root.Size().Width > ws.mainSplit.Position().X {
			t.Fatal("tool navigation overlaps the reading workspace")
		}
		for _, name := range []string{"打开工作区", "导入点表", "通信报文", "运行日志", "历史报文", "AI 诊断助手"} {
			if len(findButtons(n.root, name)) != 1 {
				t.Errorf("navigation action missing: %s", name)
			}
		}
		ws.showWorkspaceDetail(1)
		if !ws.detailsSplit.Visible() || ws.tabs.Selected() != ws.logTab {
			t.Fatal("log action must reveal and select the existing log tab")
		}
		ws.setReadOnly(true)
		ws.refreshStatus()
		if n.safety.Text != "控制：只读保护" {
			t.Fatalf("read-only status not synchronized: %s", n.safety.Text)
		}
		ws.win.Resize(fyne.NewSize(960, 620))
		if n.root.Visible() {
			t.Fatal("compact workspace must hide the navigation rail")
		}
		if ws.mainSplit.Position().X >= workspaceRailWidth {
			t.Fatal("compact workspace retains empty rail space")
		}
		if len(findButtons(ws.bar, "更多工具")) != 1 {
			t.Fatal("compact mode must retain access to secondary commands")
		}
	})
}
