package ui

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"
	"modbus-ai-studio/internal/ai"
	"modbus-ai-studio/internal/aidebug"
	"modbus-ai-studio/internal/modbus"
	"modbus-ai-studio/internal/points"
	"modbus-ai-studio/internal/recorder"
)

func (ws *Workspace) auditPoints() {
	box := widget.NewMultiLineEntry()
	box.SetText(points.AuditTable(ws.points.List()).String() + "\n仅检查当前点表，量程、单位及现场含义请结合设备手册核实。")
	box.Disable()
	dlg := dialog.NewCustom("审核点表", "关闭", box, ws.win)
	dlg.Resize(fyne.NewSize(640, 430))
	dlg.Show()
}

type reviewFaultKey struct {
	Slave         byte
	Function      modbus.FunctionCode
	Offset, Count uint16
	Status        modbus.Status
	Code          byte
}
type faultGroup struct {
	reviewFaultKey
	Attempts, LogEvents int
	Last                time.Time
	Request             uint64
	Paired              bool
}
type faultReview struct {
	Results, Failures, LogEvents, LateFrames, UnexpectedFrames int
	Top                                                        []faultGroup
}

func reviewFailures(scope aidebug.Scope, conn string, packets []modbus.Packet, logs []logEntry) faultReview {
	var out faultReview
	if conn == "" || !scope.Valid() {
		return out
	}
	groups := map[reviewFaultKey]*faultGroup{}
	tx := map[uint64]modbus.Packet{}
	seen := map[uint64]bool{}
	inScope := func(p modbus.Packet) bool {
		return p.ConnectionID == conn && p.RequestID != 0 && p.Function == scope.Function && int(p.Slave) >= scope.From && int(p.Slave) <= scope.To && p.Count > 0 && int(p.Address) >= scope.Start && int(p.Address)+int(p.Count)-1 <= scope.End && !p.IsControl()
	}
	add := func(p modbus.Packet, logged bool) {
		if !inScope(p) || p.Status == modbus.StatusSent || p.Status == modbus.StatusLate || p.Status == modbus.StatusUnexpected || p.Status == modbus.StatusCancelled || p.Status == "" {
			return
		}
		fresh := !seen[p.RequestID]
		if fresh {
			seen[p.RequestID] = true
			out.Results++
		}
		if p.Status == modbus.StatusSuccess {
			return
		}
		k := reviewFaultKey{Slave: p.Slave, Function: p.Function, Offset: p.Address, Count: p.Count, Status: p.Status}
		if ex, ok := modbus.AsException(p.Err); ok {
			k.Code = byte(ex.Code)
		}
		g := groups[k]
		if g == nil {
			g = &faultGroup{reviewFaultKey: k}
			groups[k] = g
		}
		if fresh {
			out.Failures++
			g.Attempts++
		}
		if logged {
			out.LogEvents++
			g.LogEvents++
		}
		if g.Request == 0 || p.Time.After(g.Last) {
			q, ok := tx[p.RequestID]
			g.Paired = ok && q.Slave == p.Slave && q.Address == p.Address && q.Count == p.Count && q.Function == p.Function
			g.Last = p.Time
			g.Request = p.RequestID
		}
	}
	for _, p := range packets[max(0, len(packets)-4096):] {
		if inScope(p) {
			if p.Status == modbus.StatusLate {
				out.LateFrames++
			}
			if p.Status == modbus.StatusUnexpected {
				out.UnexpectedFrames++
			}
		}
		if p.Dir == modbus.DirTX && inScope(p) {
			tx[p.RequestID] = p
		}
		add(p, false)
	}
	for _, e := range logs {
		if e.Kind != recorder.EventReadFail || e.res == nil {
			continue
		}
		if e.tx != nil && inScope(*e.tx) {
			tx[e.tx.RequestID] = *e.tx
		}
		add(*e.res, true)
	}
	for _, g := range groups {
		out.Top = append(out.Top, *g)
	}
	sort.Slice(out.Top, func(i, j int) bool {
		a, b := out.Top[i], out.Top[j]
		if a.Attempts != b.Attempts {
			return a.Attempts > b.Attempts
		}
		return a.Request > b.Request
	})
	out.Top = out.Top[:min(12, len(out.Top))]
	return out
}
func (d *debugRun) prepareReview(ws *Workspace, s aidebug.Scope, history, audit bool) {
	add := func(kind string, v any) {
		data, _ := json.Marshal(v)
		d.snapshot.Evidence = append(d.snapshot.Evidence, ai.Evidence{ID: fmt.Sprintf("E%d", len(d.snapshot.Evidence)+1), Kind: kind, Data: data})
	}
	if history {
		ws.traffic.flush()
		r := reviewFailures(s, d.client.ConnectionID(), ws.traffic.all, ws.log.entries)
		add("fault_review", r)
		d.summary += fmt.Sprintf("报文与日志 · %d 次结果 · %d 次异常 · %d 条相关故障日志 · 迟到 %d 帧 · 非预期 %d 帧\n", r.Results, r.Failures, r.LogEvents, r.LateFrames, r.UnexpectedFrames)
		for _, g := range r.Top {
			d.summary += fmt.Sprintf("请求 #%d · 站号 %d FC%02d 偏移 %d 长度 %d · %s %02X · %d 次\n", g.Request, g.Slave, g.Function, g.Offset, g.Count, g.Status, g.Code, g.Attempts)
			if d.auto == nil && g.Status == modbus.StatusException && g.Code == 2 {
				off := int(g.Offset)
				d.auto = &ai.ToolCall{Tool: "locate", Slave: int(g.Slave), Offset: &off, Count: min(125, int(g.Count))}
			}
		}
	}
	if audit {
		var ps []points.Point
		for _, p := range ws.points.List() {
			if p.Area == modbus.AreaOf(s.Function) && int(p.Offset) >= s.Start && int(p.Offset)+p.Regs()-1 <= s.End {
				ps = append(ps, p)
			}
		}
		if s.Values {
			d.tools.UseTable(ps)
		}
		report := points.AuditTable(ps)
		add("point_audit", report)
		d.summary += report.String() + "\n"
	}
}

func (d *debugRun) diagnose(ctx context.Context, c *ai.Client, s ai.Snapshot, q string) (response ai.Response, snapshot ai.Snapshot, runErr error) {
	if h := d.history; h != nil {
		h.run.Started = time.Now()
		h.save()
		defer func() { h.run.Finished = time.Now(); h.run.Status = operationStatus(runErr); h.save() }()
	}
	if d.auto != nil {
		d.auto.Local = true
		result, err := d.run(ctx, *d.auto)
		if err != nil {
			return ai.Response{}, s, err
		}
		data, err := json.Marshal(map[string]any{"request": d.auto, "result": result})
		if err != nil {
			return ai.Response{}, s, err
		}
		s.Evidence = append(s.Evidence, ai.Evidence{ID: "T1", Kind: "diagnostic_tool", Data: data})
	}
	return c.Debug(ctx, s, q, d.run)
}
