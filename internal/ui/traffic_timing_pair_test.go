package ui

import (
	"strings"
	"testing"
	"time"

	"fyne.io/fyne/v2/test"
	"modbus-ai-studio/internal/modbus"
)

func TestTrafficRequestRowsShowPairedResponseTiming(t *testing.T) {
	ws := openWS(t, test.NewTempApp(t), false)
	locked(func() {
		for _, panel := range []*trafficPanel{ws.traffic, ws.controlTraffic} {
			fn := modbus.FuncReadHoldingRegisters
			if panel == ws.controlTraffic {
				fn = modbus.FuncWriteSingleRegister
			}
			tx := modbus.Packet{Mode: modbus.ModeTCP, Slave: 1, Function: fn, RequestID: 7,
				ConnectionID: "a", Dir: modbus.DirTX, Status: modbus.StatusSent}
			rx := tx
			rx.Dir, rx.Status, rx.RTT = modbus.DirRX, modbus.StatusSuccess, 23*time.Millisecond
			panel.setPackets([]modbus.Packet{tx})
			if got, _ := panel.line(tx, false); !strings.Contains(got, "未见结果") {
				t.Fatal(got)
			}
			foreign := rx
			foreign.ConnectionID = "b"
			foreign.RTT = 90*time.Millisecond
			late := rx
			late.Status, late.RTT = modbus.StatusLate, 95*time.Millisecond
			panel.setPackets([]modbus.Packet{tx, rx, foreign, late})
			panel.filter.SetSelected(filterTX)
			if got := panel.text(); !strings.Contains(got, "对应响应 23 ms") ||
				strings.Contains(got, "90 ms") || strings.Contains(got, "95 ms") {
				t.Fatalf("TX-only filter must retain the measured, correctly paired RTT: %s", got)
			}
			rx.Status, rx.RTT, rx.ResponseTimeout = modbus.StatusTimeout, 1003*time.Millisecond, time.Second
			panel.setPackets([]modbus.Packet{tx, rx})
			for _, p := range []modbus.Packet{tx, rx} {
				if got, _ := panel.line(p, false); !strings.Contains(got, "超时 1003 ms（限时 1000 ms）") || strings.Contains(got, "对应响应") {
					t.Fatal(got)
				}
			}
			rx.Status, rx.RTT = modbus.StatusSuccess, 0
			panel.setPackets([]modbus.Packet{tx, rx})
			if got, _ := panel.line(tx, false); !strings.Contains(got, "响应耗时未知") {
				t.Fatal(got)
			}
			panel.clear()
			if got, _ := panel.line(tx, false); !strings.Contains(got, "未见结果") {
				t.Fatal("cleared result was retained: " + got)
			}
			broadcast := tx
			broadcast.Mode, broadcast.Slave = modbus.ModeRTU, 0
			if got, _ := panel.line(broadcast, false); !strings.Contains(got, "广播无应答") {
				t.Fatal(got)
			}
		}
	})
}
