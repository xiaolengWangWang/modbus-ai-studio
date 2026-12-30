package control

import (
	"context"
	"net"
	"strings"
	"testing"
	"time"

	"modbus-ai-studio/internal/modbus"
	"modbus-ai-studio/internal/simulator"
)

func TestVerificationModesWireTraffic(t *testing.T) {
	store := simulator.NewStore(32)
	srv := simulator.NewServer(modbus.ModeTCP, 1, store)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go srv.Serve(ln)
	defer srv.Close()
	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	var tx []modbus.Packet
	var detail, verdict string
	c := modbus.NewClient(conn, modbus.Options{Mode: modbus.ModeTCP, Timeout: time.Second,
		Observer: modbus.ObserverFunc(func(p modbus.Packet) {
			if p.Dir == modbus.DirTX {
				tx = append(tx, p)
			}
		}),
		OnControlResult: func(_, _, v, d string) { verdict, detail = v, d }})
	defer c.Close()
	target := Target{Slave: 1, Address: 5, Type: modbus.TypeUint16, ReadOrder: modbus.OrderAB}
	run := func(v Verification) Report {
		tx = nil
		detail = ""
		verdict = ""
		rep := VerifyWith(context.Background(), c, target, []uint16{123}, []time.Duration{0, 5 * time.Millisecond}, v)
		for _, p := range tx {
			if p.ControlGroup == "" || p.ControlGroup != rep.GroupID || p.Slave != 1 {
				t.Fatal(p)
			}
		}
		if verdict != string(rep.Result) {
			t.Fatal(rep, verdict)
		}
		return rep
	}
	r := run(Verification{Mode: WriteOnly})
	if r.Result != ResultAcknowledged || len(tx) != 1 || tx[0].Function != 6 || tx[0].Address != 5 || len(r.Readbacks) != 0 || r.OriginalRegs != nil || !strings.Contains(detail, "仅写入") {
		t.Fatal(r, tx, detail)
	}
	vals, _ := store.Registers(modbus.AreaHoldingRegisters, 5, 1)
	if vals[0] != 123 {
		t.Fatal(vals)
	}
	for fc := modbus.FunctionCode(1); fc <= 4; fc++ {
		v := Verification{Mode: Feedback, Function: fc, Address: 9, Expected: 1}
		r = run(v)
		if r.Result != ResultMismatch || len(tx) != 4 || r.OriginalRegs != nil || !strings.Contains(detail, "偏移 9") {
			t.Fatal(r, tx, detail)
		}
		for i, p := range tx {
			if i == 1 {
				if p.Function != 6 || p.Address != 5 {
					t.Fatal(p)
				}
				continue
			}
			if p.Function != fc || p.Address != 9 || p.ControlBaseline != (i == 0) {
				t.Fatal(p)
			}
		}
		v.Expected = 0
		r = run(v)
		if r.Result != ResultFeedbackMatch || !strings.Contains(r.Hint, "写入前") {
			t.Fatal(r)
		}
	}
	r = run(Verification{Mode: Feedback, Function: 3, Address: 33})
	if r.Result != ResultProtocolError || len(tx) != 1 || tx[0].Function != 3 {
		t.Fatal("unreadable feedback must prevent write", r, tx)
	}
	target.Address = 33
	r = run(Verification{Mode: WriteOnly})
	if r.Result != ResultProtocolError || len(tx) != 1 || r.WriteErr == nil {
		t.Fatal(r, tx)
	}
}
func TestVerificationRejectsUnsafeOptions(t *testing.T) {
	tg := Target{Slave: 1, Address: 8, Type: modbus.TypeUint32}
	for _, v := range []Verification{{Mode: "unexpected"}, {Mode: Feedback, Function: 6}, {Mode: Feedback, Function: 2, Expected: 2}, {Mode: Feedback, Function: 3, Address: 9}} {
		if v.Validate(tg) == nil {
			t.Fatal(v)
		}
	}
	b := 1
	tg.Bit = &b
	if (Verification{Mode: WriteOnly}).Validate(tg) == nil {
		t.Fatal("blind bit write")
	}
}
