package ui

import (
	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/widget"
)

type connectionBar struct {
	protocol, timeout, simulator fyne.CanvasObject
}

// Protocol, endpoint and response timeout are the frequently used connection
// parameters. Keep their positions stable before and after connecting.
func (ws *Workspace) buildConnectionBar(simulator fyne.CanvasObject) *fyne.Container {
	b := &connectionBar{simulator: simulator}
	b.protocol = container.NewHBox(widget.NewLabel("协议"), fixed(140, connectionParameter(ws.proto)))
	b.timeout = container.NewHBox(widget.NewLabel("超时(ms)"), fixed(72, connectionParameter(ws.timeoutE)))
	ws.connBar = b
	ws.refreshConnectionBar()
	return container.New(flowLayout{}, b.protocol, ws.tcpBox, ws.serBox, b.timeout,
		container.NewHBox(ws.connBtn, ws.connState))
}

func (ws *Workspace) refreshConnectionBar() {
	b := ws.connBar
	if b == nil {
		return
	}
	serial := ws.serialMode()
	for _, field := range []struct {
		obj     fyne.CanvasObject
		visible bool
	}{
		{b.protocol, true}, {b.timeout, true},
		{ws.serBox, serial}, {ws.tcpBox, !serial}, {b.simulator, !serial},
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
	if ws.bar != nil && ws.win.Content() != nil {
		ws.win.Content().Refresh()
	}
}

// Reapply theme overrides when fields return after switching protocols.
func refreshConnectionParameterThemes(obj fyne.CanvasObject) {
	switch o := obj.(type) {
	case *container.ThemeOverride:
		o.Refresh()
	case *fyne.Container:
		for _, child := range o.Objects {
			refreshConnectionParameterThemes(child)
		}
		if _, ok := o.Layout.(connectionFrameLayout); ok {
			o.Refresh()
		}
	}
}
