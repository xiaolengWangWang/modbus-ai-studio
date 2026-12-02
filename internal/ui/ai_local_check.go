package ui

import (
	"context"
	"fmt"

	"fyne.io/fyne/v2/dialog"
	"modbus-ai-studio/internal/modbus"
)

func aiLocalCheckRequest(target aiTarget) (modbus.Request, bool) {
	var slave byte
	var function modbus.FunctionCode
	var address uint16
	switch {
	case target.probe != nil:
		d := target.probe.def
		slave, function, address = d.Slave, d.Function, d.Start
	case target.event != nil && target.event.tx != nil:
		p := target.event.tx
		slave, function, address = p.Slave, p.Function, p.Address
	case target.packet != nil:
		p := target.packet
		if p.Status == modbus.StatusLate || p.Status == modbus.StatusUnexpected {
			return modbus.Request{}, false
		}
		slave, function, address = p.Slave, p.Function, p.Address
	case target.read != nil:
		d := target.read.def
		slave, function, address = d.Slave, d.Function, d.Start
	default:
		return modbus.Request{}, false
	}
	if target.registerOffset != nil {
		address = *target.registerOffset
	}
	if slave == 0 || !function.IsRead() {
		return modbus.Request{}, false
	}
	return modbus.Request{Slave: slave, Function: function, Address: address, Quantity: 1, NoRetry: true}, true
}

func (t *aiTool) confirmLocalCheck() {
	req, ok := aiLocalCheckRequest(t.target)
	s := t.ws.session
	if !ok || s == nil || s.client == nil || s.lost != nil {
		dialog.ShowInformation("单点只读检查", "当前目标没有可用的读取地址，或设备未连接。", t.win)
		return
	}
	// Packet and log evidence can outlive a reconnect. Never silently run an
	// old target against a different connection; probes lack this provenance.
	if t.target.probe != nil || (t.target.packet != nil && t.target.packet.ConnectionID != s.client.ConnectionID()) || (t.target.event != nil && (t.target.event.tx == nil || t.target.event.tx.ConnectionID != s.client.ConnectionID())) {
		dialog.ShowInformation("单点只读检查", "该证据不能确认属于当前连接，请选择当前连接的读取窗口或报文。", t.win)
		return
	}
	client := s.client
	message := fmt.Sprintf("将向当前连接发送一次只读请求：Slave %d，FC%02X，地址偏移 %d，数量 1，不重试。\n\n预期：正常响应说明该功能码下此地址可读；异常或超时需要结合链路及设备配置判断。", req.Slave, byte(req.Function), req.Address)
	dialog.ShowConfirm("确认单点只读检查", message, func(confirmed bool) {
		if !confirmed || t.closed || t.ws.session != s || s.client != client || s.lost != nil {
			return
		}
		go func() {
			t.ws.pollGate.RLock()
			resp, err := client.Do(context.Background(), req)
			t.ws.pollGate.RUnlock()
			uiDo(func() {
				if t.closed {
					return
				}
				result := "读取成功"
				if err != nil {
					result = "读取失败：" + err.Error()
				} else if resp != nil {
					result = fmt.Sprintf("读取成功：寄存器 %v，位 %v", resp.Registers, resp.Bits)
				}
				dialog.ShowInformation("单点只读检查结果", result, t.win)
			})
		}()
	}, t.win)
}
