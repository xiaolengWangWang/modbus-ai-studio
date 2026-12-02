package ui

import (
	"testing"

	"modbus-ai-studio/internal/modbus"
)

func TestAILocalCheckUsesSelectedOffsetAndReadOnly(t *testing.T) {
	offset := uint16(42)
	p := &modbus.Packet{Slave: 3, Function: modbus.FuncReadHoldingRegisters, Address: 10}
	req, ok := aiLocalCheckRequest(aiTarget{packet: p, registerOffset: &offset})
	if !ok || req.Slave != 3 || req.Address != 42 || req.Quantity != 1 || !req.NoRetry {
		t.Fatalf("wrong request: %+v, ok=%v", req, ok)
	}
	p.Function = modbus.FunctionCode(6)
	if _, ok := aiLocalCheckRequest(aiTarget{packet: p}); ok {
		t.Fatal("write function accepted")
	}
	p.Function, p.Slave = modbus.FuncReadHoldingRegisters, 0
	if _, ok := aiLocalCheckRequest(aiTarget{packet: p}); ok {
		t.Fatal("broadcast accepted")
	}
}
