package ui

import (
	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/widget"
)

type connectionBar struct {
	protocol, timeout, simulator, summaryBox fyne.CanvasObject
	summary                                  *widget.Label
	options                                  *widget.Button
	expanded                                 bool
}

func (ws *Workspace) buildConnectionBar(simulator fyne.CanvasObject) *fyne.Container {
	b := &connectionBar{simulator: simulator}
	b.protocol = container.NewHBox(widget.NewLabel("协议"), fixed(140, connectionParameter(ws.proto)))
	b.timeout = container.NewHBox(widget.NewLabel("超时(ms)"), fixed(72, connectionParameter(ws.timeoutE)))
	b.summary = widget.NewLabel("")
	b.summary.Truncation = fyne.TextTruncateEllipsis
	b.summaryBox = fixed(250, b.summary)
	b.options = widget.NewButton("连接参数", func() {
		b.expanded = !b.expanded
		ws.refreshConnectionBar()
	})
	b.options.Importance = widget.LowImportance
	ws.connBar = b
	ws.refreshConnectionBar()
	// Response timeout is a frequently adjusted setting and must remain an
	// editable field even when the connected endpoint is summarized.
	return container.New(flowLayout{}, b.protocol, ws.tcpBox, ws.serBox, b.simulator, ws.detectBn, b.summaryBox, b.timeout,
		container.NewHBox(ws.connBtn, ws.connState), b.options)
}

func (ws *Workspace) refreshConnectionBar() {
	b := ws.connBar
	if b == nil {
		return
	}
	s := ws.session
	if s == nil {
		b.expanded = false
	} else {
		b.summary.SetText(modeName[s.mode] + " · " + s.desc)
	}
	expanded := s == nil || b.expanded
	serial := ws.serialMode()
	for _, field := range []struct {
		obj     fyne.CanvasObject
		visible bool
	}{
		{b.protocol, expanded}, {b.timeout, true}, {ws.serBox, expanded && serial}, {ws.tcpBox, expanded && !serial},
		{b.simulator, expanded && !serial}, {ws.detectBn, expanded && !serial}, {b.options, s != nil},
		{b.summaryBox, !expanded},
	} {
		if field.visible != field.obj.Visible() {
			if field.visible {
				field.obj.Show()
				refreshConnectionParameterThemes(field.obj)
			} else {
				field.obj.Hide()
			}
		}
	}
	label := "连接参数"
	if b.expanded {
		label = "收起参数"
	}
	b.options.SetText(label)
	if ws.bar != nil && ws.win.Content() != nil {
		ws.win.Content().Refresh()
	}
}

// Reapply theme overrides when fields return from the collapsed toolbar.
// Entry text has its own renderer, which can be rebuilt while the row is hidden.
func refreshConnectionParameterThemes(obj fyne.CanvasObject) {
	switch o := obj.(type) {
	case *container.ThemeOverride:
		o.Refresh()
	case *fyne.Container:
		for _, child := range o.Objects {
			refreshConnectionParameterThemes(child)
		}
	}
}

func (ws *Workspace) moreToolsButton() *widget.Button {
	button := widget.NewButton("更多工具", nil)
	button.OnTapped = func() {
		if ws.dialogOpen() {
			return
		}
		menu := fyne.NewMenu("更多工具",
			fyne.NewMenuItem("导入点表…", ws.importPoints),
			fyne.NewMenuItem("自定义请求…", ws.openRequestTool),
			fyne.NewMenuItem("历史记录…", ws.openHistory),
		)
		pos := ws.app.Driver().AbsolutePositionForObject(button)
		widget.ShowPopUpMenuAtPosition(menu, ws.win.Canvas(), fyne.NewPos(pos.X, pos.Y+button.Size().Height))
	}
	return button
}
