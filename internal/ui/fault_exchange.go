package ui

import (
	"fmt"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"

	"modbus-ai-studio/internal/modbus"
)

func (ws *Workspace) showFaultExchange(tx, rx modbus.Packet) {
	if tx.RequestID == 0 && rx.RequestID == 0 {
		dialog.ShowInformation("本次报文", "当前缓存中没有这次请求的报文。可在历史记录中查看对应会话。", ws.win)
		return
	}
	packets := make([]*container.TabItem, 0, 2)
	for _, entry := range []struct {
		name string
		p    modbus.Packet
	}{{"发送请求", tx}, {"接收结果", rx}} {
		if entry.p.RequestID == 0 {
			continue
		}
		inspector := newInspector(ws)
		inspector.showPacket(entry.p)
		line, importance := trafficLine(entry.p, true)
		status := widget.NewLabel(line)
		status.Importance = importance
		status.Wrapping = fyne.TextWrapWord
		packets = append(packets, container.NewTabItem(entry.name, container.NewBorder(status, nil, nil, nil, inspector.root)))
	}
	p := rx
	if p.RequestID == 0 {
		p = tx
	}
	identity := fmt.Sprintf("请求 #%d · 站号 %d · FC%02X · 地址 %d · 数量 %d", p.RequestID, p.Slave, byte(p.Function), p.Address, p.Count)
	if p.ConnectionID != "" {
		identity += "\n连接 ID " + p.ConnectionID
	}
	caption := widget.NewLabel(identity)
	caption.Wrapping = fyne.TextWrapWord
	tabs := container.NewAppTabs(packets...)
	if len(packets) > 1 {
		tabs.SelectIndex(1)
	}
	d := dialog.NewCustom("本次报文", "关闭", container.NewBorder(caption, nil, nil, nil, tabs), ws.win)
	d.Resize(fyne.NewSize(660, 400))
	d.Show()
}
