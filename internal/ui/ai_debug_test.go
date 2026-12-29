package ui

import (
	"context"
	"modbus-ai-studio/internal/modbus"
	"testing"
	"time"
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
