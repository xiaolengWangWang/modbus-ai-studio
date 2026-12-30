package ui

import (
	"testing"

	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"
)

func TestToolGuide(t *testing.T) {
	ws := openWS(t, test.NewTempApp(t), false)
	locked(func() {
		main := ws.win.MainMenu()
		entries := toolGuideEntries(main)
		if len(entries) != len(toolDescriptions) {
			t.Errorf("菜单 %d 项，说明 %d 项", len(entries), len(toolDescriptions))
		}
		for _, entry := range entries {
			if entry.description == "" {
				t.Errorf("缺少说明 %s", entry.path)
			}
		}
		for _, tc := range []struct{ group, query, path string }{
			{"全部", "无点表 反馈延迟", "调试 → 搜索站号与寄存器"},
			{"读取", "只写", "读取 → 写入选中的值"},
			{"调试", "巡检", "调试 → 只读现场点检"},
			{"连接", "串口 slave id", "连接 → 站号与串口 → 修改站号（Slave ID）"},
			{"读取", "巡检", ""},
			{"全部", "没有这样的功能", ""},
		} {
			found := ""
			for _, entry := range entries {
				if entry.matches(tc.group, tc.query) {
					found = entry.path
					break
				}
			}
			if found != tc.path {
				t.Errorf("%s %s 找到 %q，预期 %q", tc.group, tc.query, found, tc.path)
			}
		}
		menu := workspaceAction(main, "工具功能说明…")
		if menu == nil {
			t.Fatal("缺少帮助入口")
		}
		menu.Action()
		search, ok := ws.win.Canvas().Focused().(*widget.Entry)
		if !ok || !ws.dialogOpen() {
			t.Fatal("说明未打开或搜索框未获得焦点")
		}
		for _, q := range []string{"只写", "没有这样的功能", "", "巡检"} {
			search.SetText(q)
		}
	})
}
