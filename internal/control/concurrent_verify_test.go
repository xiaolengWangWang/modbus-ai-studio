package control

import (
	"context"
	"net"
	"testing"
	"time"

	"modbus-ai-studio/internal/modbus"
	"modbus-ai-studio/internal/simulator"
)

func TestConcurrentBitVerificationPreservesBothBits(t *testing.T) {
	store := simulator.NewStore(8)
	srv := simulator.NewServer(modbus.ModeTCP, 1, store)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil { t.Fatal(err) }
	go srv.Serve(ln)
	t.Cleanup(func() { _ = ln.Close(); _ = srv.Close() })
	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil { t.Fatal(err) }
	c := modbus.NewClient(conn, modbus.Options{Mode: modbus.ModeTCP, Timeout: time.Second})
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	start := make(chan struct{})
	results := make(chan Report, 2)
	for i := range 2 {
		go func(bit int) {
			<-start
			target := Target{Slave: 1, Area: modbus.AreaHoldingRegisters, Type: modbus.TypeBool, ReadOrder: modbus.OrderAB, Bit: &bit}
			results <- Verify(ctx, c, target, []uint16{1}, []time.Duration{0, 100*time.Millisecond})
		}(i)
	}
	close(start)
	for range 2 {
		if rep := <-results; rep.Result != ResultPass { t.Fatalf("verify failed: %+v", rep) }
	}
	got, ok := store.Registers(modbus.AreaHoldingRegisters, 0, 1)
	if !ok || got[0] != 3 { t.Fatalf("expected both bits set, got %v", got) }
}
