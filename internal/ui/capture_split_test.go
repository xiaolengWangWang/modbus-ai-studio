package ui

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"fyne.io/fyne/v2/test"
	"modbus-ai-studio/internal/appstore"
	"modbus-ai-studio/internal/control"
	"modbus-ai-studio/internal/modbus"
	"modbus-ai-studio/internal/recorder"
)

// A real simulator connection exercises the same transport, recorder and widgets
// used by the desktop. Keep the workload fixed while changing connection count.
func TestCaptureAndControlAcrossReconnects(t *testing.T) {
	for _, tc := range []struct {
		name       string
		reconnects int
	}{{"single", 1}, {"reconnected", 4}} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			appPath := filepath.Join(dir, "app.sqlite3")
			packetPath := filepath.Join(dir, "packets.sqlite3")
			store, err := appstore.Open(appPath)
			if err != nil {
				t.Fatal(err)
			}
			r, err := recorder.Open(packetPath)
			if err != nil {
				t.Fatal(err)
			}
			ws := openWS(t, test.NewTempApp(t), false)
			locked(func() { SetAppStore(store); SetRecorder(r, packetPath, nil) })
			defer func() {
				locked(func() { ws.disconnect(); SetAppStore(nil); SetRecorder(nil, "", nil) })
				r.Close()
				store.Close()
			}()
			var ids []int64
			for n := 0; n < tc.reconnects; n++ {
				locked(ws.connect)
				waitFor(t, 5*time.Second, "模拟器连接", func() bool { return ws.session != nil })
				var s *session
				locked(func() { s = ws.session; ws.saveSnapshot() })
				ids = append(ids, s.recID)
				for i := 0; i < 4/tc.reconnects; i++ {
					_, err = s.client.Do(context.Background(), modbus.Request{Slave: 1, Function: modbus.FuncReadHoldingRegisters, Quantity: 1})
					if err != nil {
						t.Fatal(err)
					}
					rep := control.Verify(context.Background(), s.client, control.Target{Slave: 1, Address: 0, Type: modbus.TypeUint16, ReadOrder: modbus.OrderAB}, []uint16{42}, []time.Duration{0})
					if rep.Result != control.ResultPass {
						t.Fatal(rep)
					}
				}
				locked(func() {
					ws.traffic.flush()
					for _, category := range []string{"控制报文", "采集报文"} {
						ws.traffic.category.SetSelected(category)
						if len(ws.traffic.view) == 0 {
							t.Error("empty", category)
						}
						for _, i := range ws.traffic.view {
							if ws.traffic.all[i].IsControl() != (category == "控制报文") {
								t.Error("mixed live view")
							}
						}
					}
					ws.disconnect()
					ws.saveSnapshot()
				})
			}
			entries, err := store.List("workspace", 99)
			if err != nil || len(entries) != 1 {
				t.Fatalf("snapshots=%d err=%v", len(entries), err)
			}
			if err = r.Close(); err != nil {
				t.Fatal(err)
			}
			var totals [2]int
			for _, id := range ids {
				for group, v := range []bool{false, true} {
					ps, err := r.PacketsByClassFile(packetPath, id, 100, v)
					if err != nil {
						t.Fatal(err)
					}
					for _, p := range ps {
						if p.IsControl() != v {
							t.Fatal("mixed history")
						}
					}
					totals[group] += len(ps)
				}
			}
			if totals != [2]int{8, 24} {
				t.Fatalf("collection/control rows %v", totals)
			}
			if err = store.Close(); err != nil {
				t.Fatal(err)
			}
			for _, path := range []string{appPath, packetPath} {
				f, err := os.Stat(path)
				if err != nil {
					t.Fatal(err)
				}
				t.Logf("%s %d bytes", filepath.Base(path), f.Size())
			}
		})
	}
}
