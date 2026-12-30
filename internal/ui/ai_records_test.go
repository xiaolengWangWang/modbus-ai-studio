package ui

import (
	"context"
	"database/sql"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"
	"modbus-ai-studio/internal/ai"
	"modbus-ai-studio/internal/aidebug"
	"modbus-ai-studio/internal/modbus"
	"modbus-ai-studio/internal/recorder"
	"modbus-ai-studio/internal/simulator"
)

func TestAIOperationsLinkOnlyTheirOwnRequests(t *testing.T) {
	test.NewTempApp(t)
	path := filepath.Join(t.TempDir(), "records.db")
	r, err := recorder.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	srv := simulator.NewServer(modbus.ModeTCP, 1, simulator.NewStore(32))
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
	sid, err := r.StartSession(modbus.ModeTCP, "sim", 1)
	if err != nil {
		t.Fatal(err)
	}
	c := modbus.NewClient(conn, modbus.Options{Mode: modbus.ModeTCP, Timeout: time.Second,
		Observer: modbus.ObserverFunc(func(p modbus.Packet) {
			if err := r.Record(sid, p); err != nil {
				t.Error(err)
			}
		}),
		OnControlResult: func(conn, group, result, detail string) {
			if err := r.RecordControlResult(sid, conn, group, result, detail); err != nil {
				t.Error(err)
			}
		},
	})
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	owner := &session{client: c, ctx: ctx, recID: sid}
	d := debugRun{owner: owner, client: c, ui: &aiTool{ws: &Workspace{session: owner}, state: widget.NewLabel("")}, grant: &debugGrant{Slave: 1, Address: 4, Function: 6, Value: 987, Until: time.Now().Add(10 * time.Second)}}
	d.initHistory(r, aidebug.Scope{From: 1, To: 1, Function: 3, End: 31})
	h := d.history
	h.run.Started = time.Now()
	h.save()
	if _, err := c.Do(ctx, modbus.Request{Slave: 1, Function: 3, Address: 0, Quantity: 1}); err != nil {
		t.Fatal(err)
	}
	off := 0
	if _, err := d.run(ctx, ai.ToolCall{Tool: "read", Slave: 1, Offset: &off, Count: 1, Local: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.run(ctx, ai.ToolCall{Tool: "apply"}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.run(ctx, ai.ToolCall{Tool: "apply"}); err == nil {
		t.Fatal("replayed a grant")
	}
	h.run.Status = "failed"
	h.run.Finished = time.Now()
	h.save()
	if h.failed {
		t.Fatal("history persistence failed")
	}
	if err = r.Close(); err != nil {
		t.Fatal(err)
	}
	rows, err := r.AIHistoryFile(path, sid)
	if err != nil || len(rows) != 3 || rows[0].RequestIDs != "2" || !rows[0].Local || rows[1].Verdict != "PASS" || rows[1].Group == "" || rows[2].Status != "failed" || rows[2].Group != "" {
		t.Fatal(rows, err)
	}
	if text := aiHistoryText(rows, nil); !strings.Contains(text, "回读结论 PASS") || !strings.Contains(text, "请求编号 2") {
		t.Fatal(text)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var n int
	err = db.QueryRow(`SELECT count(*) FROM ai_operation_history a JOIN control_exchanges c ON a.session_id=c.session_id AND a.connection_id=c.connection_id AND a.control_group=c.group_id WHERE c.kind='WRITE' AND c.address=4`).Scan(&n)
	if err != nil || n != 1 {
		t.Fatal(n, err)
	}
}
