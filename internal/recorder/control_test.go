package recorder

import (
	"context"
	"database/sql"
	"net"
	"path/filepath"
	"testing"
	"time"

	"modbus-ai-studio/internal/control"
	"modbus-ai-studio/internal/modbus"
	"modbus-ai-studio/internal/simulator"
)

func TestControlReadbackAndVerdict(t *testing.T) {
	path := filepath.Join(t.TempDir(), "controls.sqlite3")
	r, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	srv := simulator.NewServer(modbus.ModeTCP, 1, simulator.NewStore(10))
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
	session, err := r.StartSession(modbus.ModeTCP, ln.Addr().String(), 0)
	if err != nil {
		t.Fatal(err)
	}
	client := modbus.NewClient(conn, modbus.Options{Mode: modbus.ModeTCP, Timeout: time.Second,
		Observer:        modbus.ObserverFunc(func(p modbus.Packet) { r.Record(session, p) }),
		OnControlResult: func(conn, group, result, detail string) { r.RecordControlResult(session, conn, group, result, detail) },
	})
	defer client.Close()
	target := control.Target{Slave: 1, Address: 4, Type: modbus.TypeUint16, ReadOrder: modbus.OrderAB}
	for i, fault := range []simulator.Faults{{}, {IgnoreWrites: []simulator.AddrRange{{Start: 4, Count: 1}}}} {
		srv.SetFaults(fault)
		rep := control.Verify(context.Background(), client, target, []uint16{uint16(i + 1)}, []time.Duration{0})
		if rep.Result != []control.Result{control.ResultPass, control.ResultNotApplied}[i] {
			t.Fatalf("verify: %v", rep)
		}
	}
	if err = r.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := readDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Query(`SELECT w.request_id,hex(w.command_value),hex(b.readback_value),v.status FROM control_exchanges w
		JOIN control_exchanges b USING(session_id,connection_id,group_id)
		JOIN control_exchanges v USING(session_id,connection_id,group_id)
		WHERE w.kind='WRITE' AND b.kind='READBACK' AND v.kind='VERDICT'
		AND w.status='SUCCESS' AND w.feedback_at>=w.sent_at AND b.feedback_at>=b.sent_at ORDER BY w.request_id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for i, want := range []string{"PASS", "NOT_APPLIED"} {
		var req int
		var sent, readback, status string
		if !rows.Next() {
			t.Fatal("missing write", rows.Err())
		}
		if err := rows.Scan(&req, &sent, &readback, &status); err != nil {
			t.Fatal(err)
		}
		if req != 2+i*3 || sent != []string{"0001", "0002"}[i] || readback != "0001" || status != want {
			t.Fatalf("write %d: %s/%s %s", req, sent, readback, status)
		}
	}
	if rows.Next() || rows.Err() != nil {
		t.Fatal("unexpected extra control record", rows.Err())
	}
}

func TestControlTimeoutAfterRotation(t *testing.T) {
	r, err := Open(filepath.Join(t.TempDir(), "packets.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	session, err := r.StartSession(modbus.ModeASCII, "tty", 1)
	if err != nil {
		t.Fatal(err)
	}
	p := modbus.Packet{Mode: modbus.ModeASCII, ConnectionID: "A", RequestID: 8, Slave: 1, Function: modbus.FuncWriteSingleRegister,
		Address: 3, Count: 1, Dir: modbus.DirTX, Status: modbus.StatusSent, Time: time.Now(), Raw: modbus.EncodeADU(modbus.ModeASCII, 1, 0, []byte{6, 0, 3, 0x80, 0})}
	if err := r.insert([]item{{session: session, p: p}}); err != nil {
		t.Fatal(err)
	}
	sent := p.Time.UnixMicro()
	r.dbMu.Lock()
	err = r.rotateLocked()
	r.dbMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	p.Dir, p.Status, p.Raw, p.Err, p.Time = modbus.DirRX, modbus.StatusTimeout, nil, modbus.ErrTimeout, time.Now()
	if err := r.insert([]item{{session: session, p: p}}); err != nil {
		t.Fatal(err)
	}
	p.Status, p.Raw = modbus.StatusLate, []byte("late")
	if err := r.insert([]item{{session: session, p: p}}); err != nil {
		t.Fatal(err)
	}
	var sentAt int64
	var feedback sql.NullInt64
	var value, status, detail string
	if err := r.db.QueryRow(`SELECT sent_at,feedback_at,hex(command_value),status,error FROM control_exchanges WHERE connection_id='A' AND request_id=8`).Scan(&sentAt, &feedback, &value, &status, &detail); err != nil {
		t.Fatal(err)
	}
	if sentAt != sent || feedback.Valid || value != "8000" || status != "TIMEOUT" || detail == "" {
		t.Fatalf("unexpected timeout record: %d %+v %s %s %s", sentAt, feedback, value, status, detail)
	}
}
