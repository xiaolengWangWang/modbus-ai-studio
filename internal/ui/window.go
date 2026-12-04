package ui

import (
	"math"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/driver/desktop"

	"modbus-ai-studio/platform"
)

const prefShowDetails = "view.showDetails"

var defaultWorkspaceSize = fyne.NewSize(1040, 680)

func preferredWindowSize(app fyne.App) fyne.Size {
	p := app.Preferences()
	defaultW, defaultH := float64(defaultWorkspaceSize.Width), float64(defaultWorkspaceSize.Height)
	w, h := p.FloatWithFallback("window.width", defaultW), p.FloatWithFallback("window.height", defaultH)
	if math.IsNaN(w) || math.IsInf(w, 0) || w < 640 || w > 10000 {
		w = defaultW
	}
	if math.IsNaN(h) || math.IsInf(h, 0) || h < 400 || h > 10000 {
		h = defaultH
	}
	// Apply the compact layout once to existing installations as well. Later
	// manual resizing continues to use the usual remembered dimensions.
	if !p.BoolWithFallback("window.compactSize", false) {
		w, h = math.Min(w, defaultW), math.Min(h, defaultH)
		p.SetFloat("window.width", w)
		p.SetFloat("window.height", h)
		p.SetBool("window.compactSize", true)
	}
	return fyne.NewSize(float32(w), float32(h))
}

func (ws *Workspace) saveWindowSize() {
	size := ws.win.Canvas().Size()
	if size.Width < 640 || size.Height < 400 {
		return
	}
	p := ws.app.Preferences()
	p.SetFloat("window.width", float64(size.Width))
	p.SetFloat("window.height", float64(size.Height))
}

// showDesktopWindow fits both the initial frame and the DPI-aware size.
func showDesktopWindow(w fyne.Window, want fyne.Size) {
	workW, workH := platform.WorkArea()
	w.Resize(platform.FitSize(want, workW, workH, w.Canvas().Scale()))
	w.CenterOnScreen()
	w.Show()
	w.Resize(platform.FitSize(want, workW, workH, w.Canvas().Scale()))
	w.CenterOnScreen()
}

func (ws *Workspace) showTool(w fyne.Window, kind string, fallback fyne.Size, onClose func()) {
	prefs := ws.app.Preferences()
	key := "window.tool." + kind
	width := prefs.FloatWithFallback(key+".width", float64(fallback.Width))
	height := prefs.FloatWithFallback(key+".height", float64(fallback.Height))
	if !(width >= 360 && width <= 10000) {
		width = float64(fallback.Width)
	}
	if !(height >= 250 && height <= 10000) {
		height = float64(fallback.Height)
	}
	var openedSize fyne.Size
	ws.addTool(w, func() {
		size := w.Canvas().Size()
		// An automatic screen fit should not replace a size chosen on a larger display.
		if size != openedSize && size.Width >= 360 && size.Height >= 250 {
			prefs.SetFloat(key+".width", float64(size.Width))
			prefs.SetFloat(key+".height", float64(size.Height))
		}
		onClose()
	})
	showDesktopWindow(w, fyne.NewSize(float32(width), float32(height)))
	openedSize = w.Canvas().Size()
	w.RequestFocus()
}

func (ws *Workspace) quitMenuItem() *fyne.MenuItem {
	i := fyne.NewMenuItem("退出程序", ws.quitApp)
	i.IsQuit = true
	return i
}

func (ws *Workspace) viewMenu() *fyne.Menu {
	closeToTray := fyne.NewMenuItem("关闭按钮隐藏到托盘", nil)
	closeToTray.Disabled = ws.desktop == nil || ws.desktop.tray == nil
	closeToTray.Checked = !closeToTray.Disabled && ws.app.Preferences().BoolWithFallback(prefCloseToTray, true)
	closeToTray.Action = func() {
		ws.app.Preferences().SetBool(prefCloseToTray, !closeToTray.Checked)
		if ws.desktop != nil {
			for _, w := range ws.desktop.workspaces {
				w.setMenu()
			}
		}
	}
	ws.detailsItem = fyne.NewMenuItem("通信报文与解析面板", func() { ws.setDetailsShown(!ws.detailsSplit.Visible()) })
	ws.detailsItem.Checked = ws.detailsSplit.Visible()
	ws.detailsItem.Shortcut = &desktop.CustomShortcut{KeyName: fyne.KeyJ, Modifier: fyne.KeyModifierShortcutDefault}
	return fyne.NewMenu("视图", ws.detailsItem, fyne.NewMenuItemSeparator(), closeToTray, fyne.NewMenuItemSeparator(),
		fyne.NewMenuItem("恢复默认窗口大小与布局", func() {
			workW, workH := platform.WorkArea()
			ws.win.Resize(platform.FitSize(defaultWorkspaceSize, workW, workH, ws.win.Canvas().Scale()))
			ws.setDetailsShown(true)
			ws.mainSplit.SetOffset(0.72)
			ws.detailsSplit.SetOffset(0.58)
			ws.win.CenterOnScreen()
		}))
}

// setDetailsShown 显示或隐藏下方的通信报文与解析面板。读取区是主体，隐藏后占满主窗口，能多显示几行寄存器；
// 收发照常记录，下次启动沿用这个设置。
func (ws *Workspace) setDetailsShown(on bool) {
	if on {
		ws.detailsSplit.Show()
	} else {
		ws.detailsSplit.Hide()
	}
	ws.mainSplit.Refresh()
	ws.app.Preferences().SetBool(prefShowDetails, on)
	if ws.detailsItem != nil {
		ws.detailsItem.Checked = on
		if m := ws.win.MainMenu(); m != nil {
			m.Refresh()
		}
	}
}
