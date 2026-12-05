package ui

import (
	"strings"
	"testing"
	"time"

	"modbus-ai-studio/internal/recorder"
)

func TestReadableFaultLogSummary(t *testing.T) {
	e := logEntry{Event: recorder.Event{
		Time: time.Date(2026, 12, 5, 10, 20, 30, 123000000, time.UTC),
		Kind: recorder.EventReadFail,
		Detail: "窗口 1 · Slave 2 · 03 · 超时 1003 ms（限时 1000 ms）",
		Analysis: "检查：网关连接及设备响应。",
	}}
	for _, s := range []string{"2026-12-05 10:20:30.123", "ERROR", "读取失败", "1003 ms", "1000 ms", "检查：网关连接及设备响应。"} {
		if !strings.Contains(e.text(), s) {
			t.Errorf("copied log missing %q: %s", s, e.text())
		}
	}
	if level, _ := e.severity(); level != "ERROR" {
		t.Fatal(level)
	}
	e.Kind = recorder.EventDisconnect
	if level, _ := e.severity(); level != "WARN" {
		t.Fatal(level)
	}
	e.Kind = "future_event"
	if e.kindLabel() != "future_event" {
		t.Fatal("unknown event kind lost")
	}
}
