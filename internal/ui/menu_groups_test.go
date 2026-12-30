package ui

import (
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
)

func TestWorkspaceMenuGroups(t *testing.T) {
	ws := openWS(t, test.NewTempApp(t), false)
	locked(func() {
		main := ws.win.MainMenu()
		for _, label := range debugPanels {
			if workspaceAction(main, label) == nil {
				t.Errorf("AI panel no longer accessible: %q", label)
			}
		}
		for _, label := range []string{"打开报文数据库", "搜索站号…"} {
			if workspaceAction(main, label) != nil {
				t.Errorf("redundant action %q", label)
			}
		}
		for _, menu := range main.Items {
			for _, group := range menu.Items {
				if group.ChildMenu == nil {
					continue
				}
				for _, entry := range group.ChildMenu.Items {
					if entry.Shortcut != nil {
						t.Errorf("keep shortcuts on top level: %s", entry.Label)
					}
				}
			}
		}
	})
}

func TestMenuLookupHonorsDisabledGroup(t *testing.T) {
	leaf := fyne.NewMenuItem("面板", func() {})
	group := menuGroup("组", leaf)
	m := fyne.NewMainMenu(fyne.NewMenu("调试", group))
	if workspaceAction(m, leaf.Label) != leaf {
		t.Fatal("nested action missing")
	}
	group.Disabled = true
	if workspaceAction(m, leaf.Label) != nil {
		t.Fatal("disabled group bypassed")
	}
	group.Disabled = false
	leaf.Disabled = true
	if workspaceAction(m, leaf.Label) != nil {
		t.Fatal("disabled action bypassed")
	}
}
