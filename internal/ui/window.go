package ui

import (
	"fmt"
	"math"
	"runtime"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/dialog"

	"modbus-ai-studio/platform"
)

const prefShowDetails = "view.showDetails"
const defaultReadShare = 0.76
const prefWorkspaceSize240 = "window.size240"

var defaultWorkspaceSize = fyne.NewSize(1152, 648)

func preferredWindowSize(app fyne.App) fyne.Size {
	p := app.Preferences()
	// Migrate existing installations once, then keep subsequent manual sizes.
	if !p.BoolWithFallback(prefWorkspaceSize240, false) {
		storeWindowSize(p, defaultWorkspaceSize)
		p.SetBool(prefWorkspaceSize240, true)
		return defaultWorkspaceSize
	}
	defaultW, defaultH := float64(defaultWorkspaceSize.Width), float64(defaultWorkspaceSize.Height)
	w, h := p.FloatWithFallback("window.width", defaultW), p.FloatWithFallback("window.height", defaultH)
	if math.IsNaN(w) || math.IsInf(w, 0) || w < 640 || w > 10000 {
		w = defaultW
	}
	if math.IsNaN(h) || math.IsInf(h, 0) || h < 360 || h > 10000 {
		h = defaultH
	}
	return fyne.NewSize(float32(w), float32(h))
}

// fitWorkspaceSize preserves the requested proportions when the screen is small.
func fitWorkspaceSize(want fyne.Size, workW, workH int, scale float32) fyne.Size {
	fit := platform.FitSize(want, workW, workH, scale)
	if want.Width <= 0 || want.Height <= 0 {
		return fit
	}
	ratio := min(fit.Width/want.Width, fit.Height/want.Height)
	return fyne.NewSize(want.Width*ratio, want.Height*ratio)
}

func (ws *Workspace) saveWindowSize() {
	size := ws.win.Canvas().Size()
	if size == ws.initialSize || size.Width < 640 || size.Height < 360 {
		return
	}
	storeWindowSize(ws.app.Preferences(), size)
	ws.initialSize = size
}

func storeWindowSize(p fyne.Preferences, size fyne.Size) {
	p.SetFloat("window.width", float64(size.Width))
	p.SetFloat("window.height", float64(size.Height))
}

// showDesktopWindow fits both the initial frame and the DPI-aware size.
func showDesktopWindow(w fyne.Window, want fyne.Size, fit func(fyne.Size, int, int, float32) fyne.Size) {
	workW, workH := platform.WorkArea()
	w.Resize(fit(want, workW, workH, w.Canvas().Scale()))
	w.CenterOnScreen()
	w.Show()
	w.Resize(fit(want, workW, workH, w.Canvas().Scale()))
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
	showDesktopWindow(w, fyne.NewSize(float32(width), float32(height)), platform.FitSize)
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
	presetItem := func(label string, preset LayoutPreset, key fyne.KeyName) *fyne.MenuItem {
		it := fyne.NewMenuItem(label, func() {
			if ws.presets != nil {
				ws.presets.Apply(preset)
			}
		})
		it.Checked = ws.presets != nil && ws.presets.Current() == preset
		it.Shortcut = &desktop.CustomShortcut{KeyName: key, Modifier: fyne.KeyModifierShortcutDefault}
		return it
	}
	items := []*fyne.MenuItem{
		ws.detailsItem,
		fyne.NewMenuItemSeparator(),
		presetItem("巡检布局（主表最大化）", LayoutPresetInspect, fyne.Key1),
		presetItem("排障布局（诊断台 · 规则）", LayoutPresetTroubleshoot, fyne.Key2),
		presetItem("对比布局（诊断台 · 快照）", LayoutPresetCompare, fyne.Key3),
		fyne.NewMenuItemSeparator(),
		closeToTray,
		fyne.NewMenuItemSeparator(),
		fyne.NewMenuItem("恢复默认窗口大小与布局", func() {
			workW, workH := platform.WorkArea()
			ws.win.Resize(fitWorkspaceSize(defaultWorkspaceSize, workW, workH, ws.win.Canvas().Scale()))
			ws.initialSize = ws.win.Canvas().Size()
			storeWindowSize(ws.app.Preferences(), defaultWorkspaceSize)
			ws.setDetailsShown(true)
			ws.mainSplit.SetOffset(defaultReadShare)
			ws.detailsSplit.SetOffset(0.58)
			ws.syncDiagnosticPanelActive()
			ws.win.CenterOnScreen()
		}),
	}
	items = append([]*fyne.MenuItem{ws.desktopTextSizeMenu(), ws.packetTextSizeMenu(), fyne.NewMenuItemSeparator()}, items...)
	if runtime.GOOS == "windows" {
		items = append([]*fyne.MenuItem{ws.windowsAppearanceMenu()}, items...)
	}
	return fyne.NewMenu("视图", items...)
}

// desktopTextSizeMenu changes the saved preference only; the current
// acquisition and control sessions remain untouched.
func (ws *Workspace) desktopTextSizeMenu() *fyne.MenuItem {
	selected := platform.DesktopTextSize(ws.app)
	items := make([]*fyne.MenuItem, 0, len(platform.DesktopTextSizes()))
	labels := map[int]string{12: "紧凑（默认）", 13: "标准", 14: "舒适"}
	for _, size := range platform.DesktopTextSizes() {
		item := fyne.NewMenuItem(fmt.Sprintf("%s · %d", labels[size], size), func() {
			if platform.DesktopTextSize(ws.app) == size {
				return
			}
			platform.SaveDesktopTextSize(ws.app, size)
			if ws.desktop != nil {
				for _, w := range ws.desktop.workspaces {
					w.setMenu()
				}
			} else {
				ws.setMenu()
			}
			dialog.ShowInformation("字号已保存", "下次启动程序时生效。当前采集和控制连接不会中断。", ws.win)
		})
		item.Checked = selected == size
		items = append(items, item)
	}
	menu := fyne.NewMenuItem("界面字号（下次启动生效）", nil)
	menu.ChildMenu = fyne.NewMenu("界面字号", items...)
	return menu
}

func (ws *Workspace) windowsAppearanceMenu() *fyne.MenuItem {
	selected := platform.WindowsAppearance(ws.app)
	items := make([]*fyne.MenuItem, 0, len(platform.WindowsAppearanceOptions()))
	for _, option := range platform.WindowsAppearanceOptions() {
		item := fyne.NewMenuItem(option.Label, func() {
			if platform.WindowsAppearance(ws.app) == option.ID {
				return
			}
			if !platform.ChangeWindowsAppearance(ws.app, option.ID) {
				platform.SaveWindowsAppearance(ws.app, option.ID)
				dialog.ShowInformation("主题已保存", "当前主题不支持实时切换，下次启动生效。", ws.win)
			}
			if ws.desktop != nil {
				for _, w := range ws.desktop.workspaces {
					w.refreshAppearance()
				}
			} else {
				ws.refreshAppearance()
			}
		})
		item.Checked = selected == option.ID
		items = append(items, item)
	}
	menu := fyne.NewMenuItem("主题（实时切换）", nil)
	menu.ChildMenu = fyne.NewMenu("主题", items...)
	return menu
}

// Refresh existing widgets only. Do not rebuild workspaces, sessions, or
// dialog state when the palette changes.
func (ws *Workspace) refreshAppearance() {
	if ws.closed { return }
	ws.setMenu()
	if ws.bar != nil { refreshConnectionParameterThemes(ws.bar) }
	if ws.highlight != nil { ws.highlight.SetDarkTheme(isDarkTheme(ws.app)) }
	ws.refreshAll()
	ws.traffic.list.Refresh()
	ws.controlTraffic.list.Refresh()
	if content:=ws.win.Content();content!=nil {content.Refresh()}
	for _,tool:=range ws.tools {
		if content:=tool.Content();content!=nil {content.Refresh()}
	}
}

// refreshDetailsToggle synchronizes the always-visible footer command.
func (ws *Workspace) refreshDetailsToggle() {
	if ws.detailsToggle == nil {
		return
	}
	if ws.detailsSplit.Visible() {
		ws.detailsToggle.SetText("收起报文")
	} else {
		ws.detailsToggle.SetText("展开报文")
	}
}

// setDetailsShown 显示或隐藏下方的通信报文与解析面板。读取区是主体，隐藏后占满主窗口，能多显示几行寄存器；
// 收发照常记录，下次启动沿用这个设置。
func (ws *Workspace) setDetailsShown(on bool) {
	if on {
		ws.detailsSplit.Show()
	} else {
		ws.detailsSplit.Hide()
	}
	ws.refreshDetailsToggle()
	ws.mainSplit.Refresh()
	ws.syncDiagnosticPanelActive()
	if on {
		if p := ws.activeTraffic(); p != nil {
			p.flush()
		} else if ws.tabs != nil && ws.tabs.Selected() == ws.probeTab && ws.probePanel != nil {
			ws.probePanel.onSelected()
		} else if ws.tabs != nil && ws.tabs.Selected() == ws.diagTab {
			ws.syncDiagnosticWorkbenchSelection(ws.current())
		}
	}
	ws.app.Preferences().SetBool(prefShowDetails, on)
	if ws.detailsItem != nil {
		ws.detailsItem.Checked = on
		if m := ws.win.MainMenu(); m != nil {
			m.Refresh()
		}
	}
}
