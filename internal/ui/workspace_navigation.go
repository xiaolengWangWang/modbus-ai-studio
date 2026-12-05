package ui

import (
	"fmt"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"modbus-ai-studio/internal/control"
	"modbus-ai-studio/internal/modbus"
)

// Both live pages share one device connection; the control page has its own
// bounded packet buffer, selection, filters, pause state and inspector.
type controlWorkspace struct {
	root    *fyne.Container
	details *container.Split
	traffic *trafficPanel
	inspect *inspector
	target, safety, result *widget.Label
	write *widget.Button
}

func (ws *Workspace) buildControlWorkspace() *controlWorkspace {
	p := &controlWorkspace{}
	p.inspect = newInspector(ws)
	p.inspect.selectionOnly = true
	p.inspect.placeholder = "选择控制报文，查看原值读取、控制请求、应答和回读的协议字段。"
	p.inspect.clear()
	p.traffic = newTrafficPanel(ws)
	p.traffic.setLiveClass(true)
	p.traffic.onSelect = p.inspect.showPacket
	p.traffic.onUnselect = p.inspect.clear
	p.target = widget.NewLabel("尚未选择控制测点")
	p.target.Truncation = fyne.TextTruncateEllipsis
	p.safety = widget.NewLabel("未连接")
	p.safety.Truncation = fyne.TextTruncateEllipsis
	p.result = widget.NewLabel("尚未执行控制验证")
	p.result.Truncation = fyne.TextTruncateEllipsis
	p.write = widget.NewButtonWithIcon("写入选中测点", theme.DocumentCreateIcon(), func() {
		if !ws.dialogOpen() {
			if w := ws.current(); w != nil && w.canWrite() {
				ws.showWrite(w)
			}
		}
	})
	p.write.Importance = widget.HighImportance
	p.write.Disable()
	choose := widget.NewButton("选择采集测点", func() { ws.showControlPage(false) })
	choose.Importance = widget.LowImportance
	header := container.NewVBox(
		widget.NewLabelWithStyle("设备控制", fyne.TextAlignLeading, fyne.TextStyle{Bold: true}),
		p.safety,
		container.NewBorder(nil, nil, nil, container.NewHBox(choose, p.write), p.target),
		p.result, widget.NewSeparator(),
	)
	p.details = container.NewHSplit(p.traffic.root, p.inspect.root)
	p.details.Offset = 0.64
	p.root = container.NewBorder(header, nil, nil, nil, p.details)
	p.root.Hide()
	return p
}

func (ws *Workspace) showControlPage(on bool) {
	if ws.controlPage == nil || ws.closed {
		return
	}
	if on {
		ws.mainSplit.Hide()
		ws.controlPage.root.Show()
		ws.controlPage.traffic.flush()
		ws.acquireBtn.Importance, ws.controlBtn.Importance = widget.LowImportance, widget.HighImportance
	} else {
		ws.controlPage.root.Hide()
		ws.mainSplit.Show()
		ws.acquireBtn.Importance, ws.controlBtn.Importance = widget.HighImportance, widget.LowImportance
	}
	for _, action := range ws.pageActions {
		if on {
			action.Hide()
		} else {
			action.Show()
		}
	}
	ws.acquireBtn.Refresh()
	ws.controlBtn.Refresh()
	ws.refreshStatus()
	if ws.win.Content() != nil {
		ws.win.Content().Refresh()
	}
	if !on {
		ws.refreshVisibleReads()
		ws.traffic.flush()
	}
}

func (ws *Workspace) openActiveInspectorAI() {
	if ws.controlPage != nil && ws.controlPage.root.Visible() {
		p := ws.controlPage
		p.inspect.packetContext = append([]modbus.Packet(nil), p.traffic.all...)
		p.inspect.openAI()
		return
	}
	ws.inspect.openAI()
}

func (ws *Workspace) clearActiveTraffic() {
	if ws.controlPage != nil && ws.controlPage.root.Visible() {
		ws.controlPage.traffic.clear()
		return
	}
	ws.traffic.clear()
}

func setPageLabel(l *widget.Label, text string, importance widget.Importance) {
	if l.Importance == importance && l.Text == text {
		return
	}
	l.Importance = importance
	l.SetText(text)
	l.Refresh()
}

func (p *controlWorkspace) refresh(ws *Workspace, state string, importance widget.Importance) {
	safety := " · 写入需确认"
	if ws.readOnly {
		safety = " · 只读保护：禁止写入"
	}
	setPageLabel(p.safety, state+safety, importance)
	w := ws.current()
	target := "请先在数据采集页面选择一个可写测点"
	allowed := false
	if w != nil && w.sel >= 0 {
		d := w.displayDef(w.sel)
		target = fmt.Sprintf("目标：Slave %d · %s", d.Slave, modbus.Reference(d.area(), d.Start+uint16(w.sel)))
		allowed = w.canWrite() && ws.session != nil && ws.session.lost == nil && !ws.probeRunning && !ws.scanRunning
		if !allowed {
			target += " · 当前不可写"
		}
	}
	setPageLabel(p.target, target, widget.MediumImportance)
	if allowed && p.write.Disabled() {
		p.write.Enable()
	} else if !allowed && !p.write.Disabled() {
		p.write.Disable()
	}
}

func (p *controlWorkspace) showResult(spec writeSpec, rep control.Report) {
	importance := widget.DangerImportance
	if rep.Result == control.ResultPass {
		importance = widget.SuccessImportance
	} else if rep.Result == control.ResultUnknown {
		importance = widget.WarningImportance
	}
	parts := []string{resultTitle[rep.Result], spec.title}
	if rep.OriginalRegs != nil {
		parts = append(parts, "原值 "+spec.showRegs(rep.OriginalRegs, spec.target.ReadOrder, rep.Original))
	}
	parts = append(parts, "目标 "+spec.showRegs(spec.regs, spec.target.EncodeOrder(), spec.value))
	if n := len(rep.Readbacks); n > 0 {
		last := rep.Readbacks[n-1]
		if last.Err == nil {
			parts = append(parts, "回读 "+spec.showRegs(last.Registers, spec.target.ReadOrder, last.Value))
		} else {
			parts = append(parts, "末次回读失败")
		}
	}
	setPageLabel(p.result, strings.Join(parts, " · "), importance)
}
