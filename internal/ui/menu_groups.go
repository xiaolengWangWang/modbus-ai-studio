package ui

import "fyne.io/fyne/v2"

func menuGroup(label string, items ...*fyne.MenuItem) *fyne.MenuItem {
	group := fyne.NewMenuItem(label, nil)
	group.ChildMenu = fyne.NewMenu(label, items...)
	return group
}

// AI still checks its panel allowlist before resolving the menu action.
// Skip disabled parents as well as disabled leaf actions.
func workspaceAction(main *fyne.MainMenu, label string) *fyne.MenuItem {
	for _, m := range main.Items {
		if it := actionIn(m, label); it != nil {
			return it
		}
	}
	return nil
}

func actionIn(m *fyne.Menu, label string) *fyne.MenuItem {
	for _, it := range m.Items {
		if it.Disabled {
			continue
		}
		if it.ChildMenu != nil {
			if found := actionIn(it.ChildMenu, label); found != nil {
				return found
			}
		} else if it.Label == label && it.Action != nil {
			return it
		}
	}
	return nil
}
