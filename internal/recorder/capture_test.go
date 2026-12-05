package recorder

import (
	"bytes"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"modbus-ai-studio/internal/modbus"
	"modbus-ai-studio/internal/transport"
)

func TestCaptureRoundTripRotationAndBackpressure(t *testing.T) {
	advance := fakeDay(t, time.Date(2026, 11, 1, 1, 0, 0, 0, time.UTC))
	r, err := open(filepath.Join(t.TempDir(), "packets.sqlite3"), true, 4096)
	if err != nil {
		t.Fatal(err)
	}
	id, err := r.StartSession(modbus.ModeTCP, "test:502", 1)
	if err != nil {
		t.Fatal(err)
	}
	day1 := r.Path()
	var want []transport.CaptureRecord
	start := time.Unix(1734551234, 123456789)
	var scratch = []byte{0, 3, 0, 0, 0, 1, 40, 0}
	add := func(i int) {
		p := transport.CaptureRecord{Time: start.Add(time.Duration(i) * 37 * time.Millisecond), Layer: "APP", Direction: "TX", Raw: scratch, OriginalLength: len(scratch)}
		switch i % 5 {
		case 0:
			p.Layer = "NET"
			p.LinkType = 1
			p.Direction = "RX"
			p.OriginalLength = 84
		case 1:
			p.Layer = "STATUS"
			p.Direction = ""
			p.Raw = nil
			p.OriginalLength = 0
			p.Detail = "网卡读取中止"
		case 2:
			p.Raw = []byte{}
			p.OriginalLength = 0
			p.Detail = "EOF"
		}
		if err := r.Capture(id, "generation", p); err != nil {
			t.Fatal(err)
		}
		p.Raw = bytes.Clone(p.Raw)
		want = append(want, p)
		scratch[0]++
	}
	for i := range 1000 {
		add(i)
	}
	// Wait for the first file's writer before advancing the fake date.
	for deadline := time.Now().Add(5 * time.Second); ; {
		var count int
		if err := r.db.QueryRow("SELECT COALESCE(SUM(record_count),0) FROM capture_blocks").Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count == 1000 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("only %d committed", count)
		}
		time.Sleep(10 * time.Millisecond)
	}
	advance(24 * time.Hour)
	for i := 1000; i < 1500; i++ {
		add(i)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if err := r.Capture(id, "generation", transport.CaptureRecord{}); !errors.Is(err, ErrClosed) {
		t.Fatalf("post-close: %v", err)
	}
	files, err := r.Files()
	if err != nil || len(files) != 2 || files[0] != day1 {
		t.Fatalf("rotation: %v %v", files, err)
	}
	counter := 0
	for _, file := range files {
		err := r.WalkCapturesFile(file, id, func(conn string, got transport.CaptureRecord) error {
			if conn != "generation" || counter >= len(want) {
				t.Fatalf("unexpected record %s %d", conn, counter)
			}
			w := want[counter]
			if !got.Time.Equal(w.Time) {
				t.Fatalf("record %d timestamp %v vs %v", counter, got.Time, w.Time)
			}
			got.Time = w.Time
			if !reflect.DeepEqual(got, w) {
				t.Fatalf("record %d: %#v vs %#v", counter, got, w)
			}
			counter++
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if counter != len(want) {
		t.Errorf("read back %d of %d", counter, len(want))
	}
}

func TestCaptureBatchFailureIsAtomicAndReported(t *testing.T) {
	r, err := Open(filepath.Join(t.TempDir(), "p.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	id, err := r.StartSession(modbus.ModeTCP, "x", 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.db.Exec("CREATE TRIGGER reject_decoded BEFORE INSERT ON packets BEGIN SELECT RAISE(ABORT,'simulated disk failure'); END"); err != nil {
		t.Fatal(err)
	}
	ts := time.Unix(1720222333, 123)
	if err := r.Capture(id, "connection", transport.CaptureRecord{Time: ts, Layer: "APP", Raw: []byte{1, 2}}); err != nil {
		t.Fatal(err)
	}
	r.Record(id, modbus.Packet{Time: ts, Mode: modbus.ModeTCP})
	err = r.Close()
	if err == nil || !strings.Contains(err.Error(), fmt.Sprint(id)) || !strings.Contains(err.Error(), "simulated disk failure") {
		t.Fatalf("write error: %v", err)
	}
	if n := r.Dropped.Load(); n != 2 {
		t.Fatalf("lost=%d", n)
	}
	if err := r.WalkCapturesFile(r.Path(), id, func(string, transport.CaptureRecord) error { t.Fatal("capture committed despite rollback"); return nil }); err != nil {
		t.Fatal(err)
	}
}

func TestCompactPacketCodecs(t *testing.T) {
	for _, mode := range []modbus.Mode{modbus.ModeTCP, modbus.ModeRTU, modbus.ModeASCII, modbus.ModeRTUOverTCP, modbus.ModeASCIIOverTCP} {
		p := modbus.Packet{Mode: mode, Slave: 7, TxID: 32, Function: 3, Address: 0x234, Count: 2}
		for i, pdu := range [][]byte{addressCount(p), {3, 4, 0, 1, 0, 2}} {
			want := modbus.EncodeADU(mode, p.Slave, p.TxID, pdu)
			p.Raw = want
			raw, c, err := encodePacket(p)
			if err != nil || c != codecAddressCount+i {
				t.Fatalf("%s codec %d err %v", mode, c, err)
			}
			p.Raw = raw
			got, err := decodePacket(p, c)
			if err != nil || !bytes.Equal(got, want) {
				t.Fatalf("%s compact round trip %x vs %x", mode, got, want)
			}
			// Different envelope, truncated frame, and noncanonical spelling must survive unchanged.
			for _, mut := range [][]byte{want[:len(want)-2], bytes.ToLower(want), append([]byte{0xFF}, want[1:]...)} {
				p.Raw = mut
				raw, c, err = encodePacket(p)
				if err != nil {
					t.Fatal(err)
				}
				p.Raw = raw
				got, err = decodePacket(p, c)
				if err != nil || !bytes.Equal(got, mut) {
					t.Fatalf("damaged %s frame canonicalized: %x vs %x", mode, got, mut)
				}
			}
		}
	}
}

// Compare the same rows at the same checkpoint and page packing, using raw codec 0 as
// the baseline. Baseline without capture blocks models the former decoded-only workload.
func TestPollingArchiveSize(t *testing.T) {
	for _, connections := range []int{1, 20} {
		dir := t.TempDir()
		r, err := open(filepath.Join(dir, "packets.sqlite3"), false, 20000)
		if err != nil {
			t.Fatal(err)
		}
		for k := range connections {
			id, err := r.StartSession(modbus.ModeTCP, "local simulated device", 1)
			if err != nil {
				t.Fatal(err)
			}
			for i := range 2000 / connections {
				p := modbus.Packet{Time: time.Unix(1722330000, int64(k*2000/connections+i)*1e6), Mode: modbus.ModeTCP, Slave: 1, TxID: uint16(i + 1), RequestID: uint64(i + 1), Function: 3, Count: 2, ConnectionID: fmt.Sprintf("simulated-%d", k)}
				for side, pdu := range [][]byte{addressCount(p), {3, 4, 0, 1, 0, 2}} {
					if side == 0 {
						p.Dir = modbus.DirTX
						p.Status = modbus.StatusSent
					} else {
						p.Dir = modbus.DirRX
						p.Status = modbus.StatusSuccess
						p.Time = p.Time.Add(20 * time.Microsecond)
					}
					p.Raw = modbus.EncodeADU(p.Mode, p.Slave, p.TxID, pdu)
					if err := r.Record(id, p); err != nil { t.Fatal(err) }
					if err := r.Capture(id, p.ConnectionID, transport.CaptureRecord{Time: p.Time, Layer: "APP", Direction: string(p.Dir), OriginalLength: len(p.Raw), Raw: p.Raw}); err != nil {
						t.Fatal(err)
					}
				}
			}
			if err := r.EndSession(id); err != nil {
				t.Fatal(err)
			}
		}
		if err := r.Close(); err != nil {
			t.Fatal(err)
		}
		path := r.Path()
		snapshotBytes := func(label string) int64 {
			out := filepath.Join(dir, label+".snap")
			if err := Snapshot(path, out); err != nil {
				t.Fatal(err)
			}
			stat, err := os.Stat(out)
			if err != nil {
				t.Fatal(err)
			}
			return stat.Size()
		}
		compressed := snapshotBytes("compressed")
		db, err := sql.Open(driverName, writeDSN(path))
		if err != nil {
			t.Fatal(err)
		}
		tx, err := db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		type update struct {
			id   int64
			data []byte
		}
		var blocks []update
		rows, err := tx.Query("SELECT id,codec,data FROM capture_blocks")
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var u update
			var codec int
			if err := rows.Scan(&u.id, &codec, &u.data); err != nil {
				t.Fatal(err)
			}
			u.data, err = decodeData(u.data, codec)
			if err != nil {
				t.Fatal(err)
			}
			blocks = append(blocks, u)
		}
		if err := rows.Close(); err != nil {
			t.Fatal(err)
		}
		for _, u := range blocks {
			if _, err = tx.Exec("UPDATE capture_blocks SET codec=0,data=? WHERE id=?", u.data, u.id); err != nil {
				t.Fatal(err)
			}
		}
		rows, err = tx.Query("SELECT id,protocol,slave,tx_id,function,address,count,raw,raw_codec FROM packets")
		if err != nil {
			t.Fatal(err)
		}
		var packets []update
		for rows.Next() {
			var u update
			var p modbus.Packet
			var c int
			if err := rows.Scan(&u.id, &p.Mode, &p.Slave, &p.TxID, &p.Function, &p.Address, &p.Count, &p.Raw, &c); err != nil {
				t.Fatal(err)
			}
			u.data, err = decodePacket(p, c)
			if err != nil {
				t.Fatal(err)
			}
			packets = append(packets, u)
		}
		if err := rows.Close(); err != nil {
			t.Fatal(err)
		}
		if len(packets) != 4000 {
			t.Fatal("lost decoded packets")
		}
		for _, u := range packets {
			if _, err = tx.Exec("UPDATE packets SET raw_codec=0,raw=? WHERE id=?", u.data, u.id); err != nil {
				t.Fatal(err)
			}
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		plain := snapshotBytes("plain")
		if _, err := db.Exec("DELETE FROM capture_blocks"); err != nil {
			t.Fatal(err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		prior := snapshotBytes("decoded-only")
		if compressed >= plain {
			t.Fatalf("compressed=%d raw=%d", compressed, plain)
		}
		t.Logf("sessions=%d packets=4000 APP=4000 compressed=%d uncompressed=%d baseline decoded-only=%d bytes", connections, compressed, plain, prior)
	}
}
