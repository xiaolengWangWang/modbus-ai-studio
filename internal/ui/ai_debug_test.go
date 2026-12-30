package ui

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"
	"modbus-ai-studio/internal/ai"
	"modbus-ai-studio/internal/aidebug"
	"modbus-ai-studio/internal/modbus"
)

func TestAIDebugGrant(t *testing.T) {
	now := time.Now()
	g := debugGrant{Slave: 1, Function: modbus.FuncWriteSingleCoil, Value: 1, Until: now.Add(time.Second)}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if g.consume(ctx, now) || g.consume(context.Background(), g.Until) {
		t.Fatal("cancelled/expired grant accepted")
	}
	g.Value = 2
	if g.consume(context.Background(), now) {
		t.Fatal("invalid coil accepted")
	}
	g.Value = 1
	if !g.consume(context.Background(), now) || g.consume(context.Background(), now) {
		t.Fatal("grant must work exactly once")
	}
}

type stationReportDevice struct{ seen []byte }

func (*stationReportDevice) Mode() modbus.Mode { return modbus.ModeTCP }
func (dev *stationReportDevice) Do(_ context.Context, req modbus.Request) (*modbus.Response, error) {
	dev.seen = append(dev.seen, req.Slave)
	return &modbus.Response{Registers: []uint16{42}}, nil
}
func TestAIStationReportUsesAuthorizedRange(t *testing.T) {
	test.NewTempApp(t)
	for _, tc := range []struct {
		to    int
		label string
		want  []byte
	}{
		{7, "授权站号 7", []byte{7}},
		{9, "授权站号 7–9", []byte{7, 8, 9}},
	} {
		dev := &stationReportDevice{}
		owner := &session{}
		d := debugRun{owner: owner, ui: &aiTool{ws: &Workspace{session: owner}, state: widget.NewLabel("")}, tools: aidebug.New(aidebug.Scope{From: 7, To: tc.to, Function: 3, Start: 5, End: 12}, dev)}
		off := 5
		if _, err := d.run(context.Background(), ai.ToolCall{Tool: "stations", Offset: &off, Count: 1}); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(dev.seen, tc.want) {
			t.Fatalf("probed %v, want %v", dev.seen, tc.want)
		}
		if _, err := d.run(context.Background(), ai.ToolCall{Tool: "read", Slave: 7, Offset: &off, Count: 1}); err != nil {
			t.Fatal(err)
		}
		report := d.report()
		if strings.Contains(report, "Slave 0") || !strings.Contains(report, "T1 · stations · "+tc.label+" · 偏移 5 · 数量 1") || !strings.Contains(report, "T2 · read · Slave 7 · 偏移 5 · 数量 1") {
			t.Fatal(report)
		}
	}
}
