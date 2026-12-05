package ui

import (
	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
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
			} else {
				field.obj.Hide()
			}
		}
	}
	ws.relayoutConnectionBar()
}

// Resize only the toolbar containers, preserving the scoped widget themes.
// Container.Refresh walks all its children and re-registers every scoped
// theme, invalidating their font caches even on a simple label change.
func (ws *Workspace) relayoutConnectionBar() {
	if ws.bar == nil {
		return
	}
	root, ok := ws.win.Content().(*fyne.Container)
	if !ok || root.Layout == nil {
		return
	}
	root.Layout.Layout(root.Objects, root.Size())
	var layout func(*fyne.Container)
	layout = func(c *fyne.Container) {
		if c.Layout != nil {
			c.Layout.Layout(c.Objects, c.Size())
		}
		for _, child := range c.Objects {
			if c, ok := child.(*fyne.Container); ok && c.Visible() {
				layout(c)
			}
		}
	}
	layout(ws.bar)
	canvas.Refresh(root)
}
