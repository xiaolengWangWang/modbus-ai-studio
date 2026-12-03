package ui

import (
	"errors"
	"strings"
	"testing"
	"time"

	"fyne.io/fyne/v2/test"
	"modbus-ai-studio/internal/modbus"
)

func TestTimeoutTrafficUsesObservedMetadata(t *testing.T) {
	p := modbus.Packet{Dir: modbus.DirRX, Status: modbus.StatusTimeout, ResponseTimeout: time.Second, RTT: 1100 * time.Millisecond}
	line, _ := trafficLine(p, false)
	if !strings.Contains(line, "响应超时") || !strings.Contains(line, "限时") || !strings.Contains(line, "等待") {
		t.Fatal(line)
	}
	p.ResponseTimeout, p.RTT = 0, 0
	line, _ = trafficLine(p, false)
	if strings.Contains(line, "限时") || strings.Contains(line, "等待") {
		t.Fatalf("must not invent historical metadata: %s", line)
	}
}

func TestFaultLogExchangeButtonRequiresMatchingIdentity(t *testing.T) {
	ws := openWS(t, test.NewTempApp(t), false)
	tx := modbus.Packet{ConnectionID: "conn", RequestID: 4, Dir: modbus.DirTX, Raw: []byte{1}}
	rx := modbus.Packet{ConnectionID: "conn", RequestID: 4, Dir: modbus.DirRX, Status: modbus.StatusTimeout}
	locked(func() {
		ws.inspect.showLog(newLogEntry("read_fail", 1, "超时", nil, tx, rx, nil))
		if !ws.inspect.exchangeBtn.Visible() {
			t.Fatal("匹配的日志应提供查看报文")
		}
		test.Tap(ws.inspect.exchangeBtn)
		if ws.win.Canvas().Overlays().Top() == nil {
			t.Fatal("点击后应显示报文")
		}
		rx.ConnectionID = "other"
		ws.inspect.showLog(newLogEntry("read_fail", 1, "超时", nil, tx, rx, nil))
		if ws.inspect.exchangeBtn.Visible() {
			t.Fatal("不同连接的报文不能配对")
		}
	})
}

func TestDialFailureExplainsStage(t *testing.T) {
	err := &dialFailure{err: errors.New("test"), elapsed: 100 * time.Millisecond}
	text := strings.Join(connectFailCause(connConfig{mode: modbus.ModeTCP}, err), " ")
	if !strings.Contains(text, "TCP 拨号") || !strings.Contains(text, "连接超时") || !strings.Contains(text, "尚未发送 Modbus 请求") {
		t.Fatal(text)
	}
}
