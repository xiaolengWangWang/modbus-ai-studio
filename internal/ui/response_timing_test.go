package ui

import (
	"strings"
	"testing"
	"time"

	"modbus-ai-studio/internal/modbus"
)

func TestResponseTimingDisplay(t *testing.T) {
	for _, tc := range []struct {
		status             modbus.Status
		label, detailLabel string
	}{
		{modbus.StatusSuccess, "[响应", "响应时间"}, {modbus.StatusException, "[响应", "响应时间"},
		{modbus.StatusNonstandard, "[响应", "响应时间"}, {modbus.StatusCRCError, "归属未确认", "归属未确认"},
		{modbus.StatusLate, "[原请求", "原请求耗时"}, {modbus.StatusTimeout, "[超时", "等待耗时"},
	} {
		p := modbus.Packet{Dir: modbus.DirRX, Status: tc.status, RTT: 23 * time.Millisecond}
		line, _ := trafficLine(p, false)
		if !strings.Contains(line, tc.label) || !strings.Contains(line, "23 ms") {
			t.Errorf("%s: %s", tc.status, line)
		}
		if detail := rowsText(describePacket(p, nil)); !strings.Contains(detail, tc.detailLabel) || !strings.Contains(detail, "23 ms") {
			t.Errorf("%s: %s", tc.status, detail)
		}
	}
	p := modbus.Packet{Dir: modbus.DirRX, Status: modbus.StatusLate, Raw: []byte{1}}
	line, _ := trafficLine(p, false)
	if !strings.Contains(line, "耗时未知") {
		t.Fatalf("未知时间不能编造：%s", line)
	}
	p = modbus.Packet{Dir: modbus.DirRX, Status: modbus.StatusSuccess, RequestID: 12, RTT: 23 * time.Millisecond, Raw: []byte{0xAA, 0xBB}}
	line, _ = trafficLine(p, false)
	if !strings.HasPrefix(line, "Rx:000012 [响应 23 ms]-AA BB") {
		t.Fatalf("时间应在原始字节前：%s", line)
	}
	p.Dir, p.Status = modbus.DirTX, modbus.StatusSent
	line, _ = trafficLine(p, false)
	if line != "Tx:000012-AA BB" {
		t.Fatalf("发送行格式不应变化：%s", line)
	}
}
