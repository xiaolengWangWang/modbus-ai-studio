package ui

import (
	"fmt"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/theme"
)

const prefPacketTextSize = "desktop.packet-text-size"

func packetTextSize(app fyne.App) int {
	n := app.Preferences().IntWithFallback(prefPacketTextSize, 0)
	if n >= 10 && n <= 16 { return n }
	return 0
}

type packetTextTheme struct {
	fyne.Theme
	size int
}

func (t packetTextTheme) Size(n fyne.ThemeSizeName) float32 {
	if n == theme.SizeNameText && t.size >= 10 && t.size <= 16 {
		return float32(t.size)
	}
	return t.Theme.Size(n)
}

func packetCompact(obj fyne.CanvasObject, size int) *container.ThemeOverride {
	return container.NewThemeOverride(obj, packetTextTheme{Theme:compactTheme{appTheme()}, size:size})
}

func (ws *Workspace) packetTextSizeMenu() *fyne.MenuItem {
	selected := packetTextSize(ws.app)
	var items []*fyne.MenuItem
	for _, size := range []int{0,10,11,12,13,14,15,16} {
		label := fmt.Sprintf("%d", size)
		if size == 0 { label = "跟随界面字号（默认）" }
		item := fyne.NewMenuItem(label, func() {
			if packetTextSize(ws.app) == size { return }
			ws.app.Preferences().SetInt(prefPacketTextSize,size)
			if ws.desktop != nil {
				for _, w := range ws.desktop.workspaces { w.setMenu() }
			} else { ws.setMenu() }
			dialog.ShowInformation("报文字号已保存","新建工作区或下次启动程序后生效，当前连接不会中断。",ws.win)
		})
		item.Checked = selected == size
		items = append(items,item)
	}
	menu := fyne.NewMenuItem("报文字号（新窗口或下次启动生效）",nil)
	menu.ChildMenu = fyne.NewMenu("报文字号",items...)
	return menu
}
