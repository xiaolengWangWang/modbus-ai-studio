package ui

import (
	"testing"

	"modbus-ai-studio/internal/modbus"
)

func TestFaultExchangeUsesConnectionAndRequestIdentity(t *testing.T) {
	var r packetRing
	for _, p := range []modbus.Packet{
		{ConnectionID: "old", RequestID: 1, Dir: modbus.DirTX, Raw: []byte{1}},
		{ConnectionID: "old", RequestID: 1, Dir: modbus.DirRX, Status: modbus.StatusTimeout},
		{ConnectionID: "new", RequestID: 1, Dir: modbus.DirTX, Raw: []byte{2}},
		{ConnectionID: "new", RequestID: 1, Dir: modbus.DirRX, Status: modbus.StatusTimeout},
	} {
		r.push(p)
	}
	tx, res, ok := r.exchange(func(p modbus.Packet) bool { return p.ConnectionID == "old" && p.RequestID == 1 })
	if !ok || tx.ConnectionID != "old" || res.ConnectionID != "old" || len(tx.Raw) != 1 || tx.Raw[0] != 1 {
		t.Fatalf("wrong exchange: tx=%+v res=%+v ok=%v", tx, res, ok)
	}
}
