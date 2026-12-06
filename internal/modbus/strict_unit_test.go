package modbus

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"testing"
	"time"
)

func TestTCPUnitIDStrictAndCompatibility(t *testing.T) {
	for _, strict := range []bool{false, true} {
		t.Run(map[bool]string{false: "compatibility", true: "strict"}[strict], func(t *testing.T) {
			a, b := net.Pipe()
			defer a.Close()
			defer b.Close()
			go func() {
				defer b.Close()
				_ = b.SetDeadline(time.Now().Add(2*time.Second))
				var req [12]byte
				if _, err := io.ReadFull(b, req[:]); err != nil { return }
				tx := binary.BigEndian.Uint16(req[:2])
				_, _ = b.Write(EncodeADU(ModeTCP, 2, tx, []byte{3,2,0,11}))
				if strict {
					_, _ = b.Write(EncodeADU(ModeTCP, 1, tx, []byte{3,2,0,22}))
				}
			}()
			c := NewClient(a, Options{Mode: ModeTCP, Timeout: time.Second, StrictUnitID: strict})
			resp, err := c.Do(context.Background(), Request{Slave:1, Function:FuncReadHoldingRegisters, Quantity:1})
			if err != nil { t.Fatal(err) }
			want := uint16(11)
			if strict { want = 22 }
			if len(resp.Registers) != 1 || resp.Registers[0] != want { t.Fatalf("got %v want %d", resp.Registers, want) }
		})
	}
}
