package control

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"modbus-ai-studio/internal/modbus"
	"modbus-ai-studio/internal/simulator"
)

func TestInvalidVerifiedWritesHaveNoTraffic(t *testing.T) {
	badBit := 16
	for _, mode := range []modbus.Mode{modbus.ModeRTU, modbus.ModeRTUOverTCP, modbus.ModeASCII, modbus.ModeASCIIOverTCP, modbus.ModeTCP} {
		t.Run(string(mode), func(t *testing.T) {
			// A nil transport deliberately panics if validation permits any I/O.
			c := modbus.NewClient(nil, modbus.Options{Mode: mode})
			valid := Target{Slave: 1, Type: modbus.TypeUint16, ReadOrder: modbus.OrderAB}
			cases := []struct {
				target Target
				regs []uint16
			}{
				{valid, nil},
				{valid, []uint16{1, 2}},
				{Target{Slave: 1, Type: modbus.TypeBool, ReadOrder: modbus.OrderAB, Bit: &badBit}, []uint16{1}},
				{Target{Slave: 1, Area: modbus.AreaCoils}, []uint16{2}},
				{Target{Slave: 1, Type: modbus.TypeFloat32, ReadOrder: modbus.OrderABCD, Address: 65535}, []uint16{0, 0}},
				{Target{Slave: 1, Type: modbus.TypeFloat32, ReadOrder: modbus.OrderABCD}, []uint16{0x7f80, 0}},
			}
			if mode != modbus.ModeTCP {
				broadcast := valid
				broadcast.Slave = 0
				cases = append(cases, struct { target Target; regs []uint16 }{broadcast, []uint16{1}})
			}
			for i, tc := range cases {
				rep := Verify(context.Background(), c, tc.target, tc.regs, []time.Duration{0})
				if rep.Result != ResultProtocolError || len(rep.Readbacks) != 0 {
					t.Errorf("case %d: unexpected report %+v", i, rep)
				}
			}
		})
	}
}

func TestClassifyMissingFinalReadback(t *testing.T) {
	target := Target{Type: modbus.TypeUint16, ReadOrder: modbus.OrderAB}
	for _, readbacks := range [][]Readback{nil, {{Registers: []uint16{2}}, {Err: modbus.ErrTimeout}}} {
		if got, _ := classify(target, Report{OriginalRegs: []uint16{1}, Written: []uint16{2}, Readbacks: readbacks}); got != ResultUnknown {
			t.Fatalf("missing final readback must be UNKNOWN, got %s", got)
		}
	}
}

func TestRestoreBitPreservesOtherBits(t *testing.T) {
	store := simulator.NewStore(10)
	store.SetRegisters(modbus.AreaHoldingRegisters, 0, []uint16{0x00F0})
	srv := simulator.NewServer(modbus.ModeTCP, 1, store)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil { t.Fatal(err) }
	go srv.Serve(ln)
	t.Cleanup(func() { _ = ln.Close(); _ = srv.Close() })
	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil { t.Fatal(err) }
	c := modbus.NewClient(conn, modbus.Options{Mode: modbus.ModeTCP, Timeout: time.Second})
	defer c.Close()
	b := 0
	target := Target{Slave: 1, Type: modbus.TypeBool, ReadOrder: modbus.OrderAB, Bit: &b}
	rep := Verify(context.Background(), c, target, []uint16{1}, []time.Duration{0})
	if rep.Result != ResultPass { t.Fatalf("verify: %+v", rep) }
	store.SetRegisters(modbus.AreaHoldingRegisters, 0, []uint16{0x80F1})
	if err := Restore(context.Background(), c, target, rep.OriginalRegs); err != nil { t.Fatal(err) }
	got, _ := store.Registers(modbus.AreaHoldingRegisters, 0, 1)
	if got[0] != 0x80F0 { t.Fatalf("restore overwrote unrelated bits: %04X", got[0]) }
}

func TestBroadcastReadRejectedWithoutTransport(t *testing.T) {
	for _, mode := range []modbus.Mode{modbus.ModeRTU, modbus.ModeRTUOverTCP, modbus.ModeASCII, modbus.ModeASCIIOverTCP} {
		c := modbus.NewClient(nil, modbus.Options{Mode: mode})
		resp, err := c.Do(context.Background(), modbus.Request{Slave: 0, Function: modbus.FuncReadHoldingRegisters, Quantity: 1})
		if resp != nil || !errors.Is(err, modbus.ErrInvalidRequest) { t.Fatalf("%s: %v %v", mode, resp, err) }
	}
}
