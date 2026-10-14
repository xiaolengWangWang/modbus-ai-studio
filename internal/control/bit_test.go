package control

import (
	"context"
	"net"
	"testing"
	"time"

	"modbus-ai-studio/internal/modbus"
	"modbus-ai-studio/internal/simulator"
)

// 写保持寄存器里的一位：先读整个寄存器，只改这一位，用 FC06 写回；回读只比较这一位。
func TestVerifyRegisterBit(t *testing.T) {
	store := simulator.NewStore(10)
	store.SetRegisters(modbus.AreaHoldingRegisters, 0, []uint16{0x00F0})
	srv := simulator.NewServer(modbus.ModeTCP, 1, store)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	c := modbus.NewClient(conn, modbus.Options{Mode: modbus.ModeTCP, Timeout: time.Second})
	defer c.Close()
	fast := []time.Duration{0, 10 * time.Millisecond}

	for _, step := range []struct {
		bit  int
		on   float64
		want uint16
	}{{0, 1, 0x00F1}, {4, 0, 0x00E1}, {15, 1, 0x80E1}} {
		b := step.bit
		tg := Target{Slave: 1, Area: modbus.AreaHoldingRegisters, Address: 0, Type: modbus.TypeBool, ReadOrder: modbus.OrderAB, Bit: &b}
		regs, _, err := Encode(tg, step.on)
		if err != nil {
			t.Fatal(err)
		}
		rep := Verify(context.Background(), c, tg, regs, fast)
		got, _ := store.Registers(modbus.AreaHoldingRegisters, 0, 1)
		if rep.Result != ResultPass || got[0] != step.want || rep.Written[0] != step.want || rep.Target != step.on {
			t.Fatalf("第 %d 位写 %v：%s（%s），寄存器 0x%04X，写入 0x%04X，应为 0x%04X", b, step.on, rep.Result, rep.Hint, got[0], rep.Written[0], step.want)
		}
		if req := WriteRequest(tg, rep.Written); req.Function != modbus.FuncWriteSingleRegister {
			t.Errorf("应用 FC06 写回整个寄存器，实际 %s", req.Function)
		}
	}
	b := 3
	if _, _, err := Encode(Target{Type: modbus.TypeBool, Bit: &b}, 2); err == nil {
		t.Error("位只能写 0 或 1")
	}
}
