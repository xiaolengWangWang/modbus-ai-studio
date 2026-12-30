package ui

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"strings"
	"time"

	"modbus-ai-studio/internal/ai"
	"modbus-ai-studio/internal/aidebug"
	"modbus-ai-studio/internal/modbus"
	"modbus-ai-studio/internal/recorder"
)

// Invoked only by the serial debug worker. DoWithIdentity returns the request
// allocated by the client while holding its wire lock, even on exceptions.
type debugHistory struct {
	client *modbus.Client
	db     *recorder.Recorder
	run    recorder.AIRun
	step   *recorder.AIOperation
	number int
	failed bool
}

func (h *debugHistory) Mode() modbus.Mode { return h.client.Mode() }
func (h *debugHistory) Do(ctx context.Context, r modbus.Request) (*modbus.Response, error) {
	resp, conn, id, err := h.client.DoWithIdentity(ctx, r)
	if h.step != nil && id != 0 && conn == h.run.Connection {
		h.step.Requests = append(h.step.Requests, id)
	}
	return resp, err
}

func (d *debugRun) initHistory(db *recorder.Recorder, scope aidebug.Scope) {
	if db == nil || d.owner.recID == 0 {
		return
	}
	h := &debugHistory{client: d.client, db: db, run: recorder.AIRun{ID: rand.Text(), Connection: d.client.ConnectionID(), Session: d.owner.recID, From: scope.From, To: scope.To, Function: int(scope.Function), Start: scope.Start, End: scope.End, Values: scope.Values, Status: "running"}}
	if g := d.grant; g != nil {
		h.run.Grant = &recorder.AIGrant{Function: int(g.Function), Offset: int(g.Address), Until: g.Until}
	}
	d.history = h
	d.tools = aidebug.New(scope, h)
}
func operationStatus(err error) string {
	switch {
	case err == nil:
		return "completed"
	case errors.Is(err, context.Canceled):
		return "cancelled"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	default:
		return "failed"
	}
}
func (h *debugHistory) save() {
	if err := h.db.RecordAI(h.run, h.step); err != nil {
		h.failed = true
	}
}
func (h *debugHistory) beginStep(a ai.ToolCall) {
	h.number++
	op := &recorder.AIOperation{Step: h.number, Tool: a.Tool, Slave: a.Slave, Function: h.run.Function, Address: a.Offset, Quantity: a.Count, Started: time.Now(), Status: "running", Local: a.Local}
	if a.Tool == "panel" {
		op.Function = 0
	}
	if a.Tool == "apply" {
		op.Function = 0
		if g := h.run.Grant; g != nil {
			op.Function, op.Slave, op.Address, op.Quantity = g.Function, h.run.From, &g.Offset, 1
		}
	}
	h.step = op
	h.save()
}
func (h *debugHistory) finishStep(err error) {
	h.step.Finished = time.Now()
	h.step.Status = operationStatus(err)
	h.save()
	h.step = nil
}
func (d *debugRun) historyNote() string {
	if d.history == nil {
		return "本次未启用报文数据库记录。\n"
	}
	if d.history.failed {
		return "部分自主操作记录未能保存，请核对报文数据库。\n"
	}
	return fmt.Sprintf("本地调试记录 %s\n", d.history.run.ID)
}

func aiHistoryText(rows []recorder.AIHistoryRow, err error) string {
	if err != nil {
		return "读取 AI 操作记录失败：" + err.Error()
	}
	if len(rows) == 0 {
		return "所选连接在此文件中没有 AI 自主操作记录。"
	}
	status := map[string]string{"running": "未记录结束", "completed": "已完成", "failed": "失败", "timeout": "超时", "cancelled": "已取消"}
	var b strings.Builder
	b.WriteString("当前文件最近 50 轮。步骤完成表示工具已返回，写入是否生效请核对回读结论。\n")
	var previous string
	for _, x := range rows {
		if x.RunID != previous {
			fmt.Fprintf(&b, "\n%s · 调试 %s · %s · 连接 %s · 站号 %d–%d · 偏移 %d–%d\n", time.UnixMilli(x.Started).Format("2006-01-02 15:04:05"), x.RunID, status[x.RunStatus], x.Connection, x.From, x.To, x.Start, x.End)
			previous = x.RunID
		}
		if x.Step == 0 {
			b.WriteString("  此文件未记录工具步骤。\n")
			continue
		}
		origin := "模型"
		if x.Local {
			origin = "本地接续"
		}
		fmt.Fprintf(&b, "  %s  T%d · %s · %s · %s", time.UnixMilli(x.Started).Format("15:04:05.000"), x.Step, origin, x.Tool, status[x.Status])
		if x.Slave > 0 {
			fmt.Fprintf(&b, " · 站号 %d", x.Slave)
		}
		if x.Tool != "panel" {
			fmt.Fprintf(&b, " · FC%02d", x.Function)
		}
		if x.Address >= 0 {
			fmt.Fprintf(&b, " · 偏移 %d · 数量 %d", x.Address, x.Quantity)
		}
		switch x.Verdict {
		case "ACK_ONLY":
			b.WriteString(" · 仅写入，已应答，未回读")
		case "FEEDBACK_MATCH":
			b.WriteString(" · 指定反馈值符合期望")
		case "":
		default:
			fmt.Fprintf(&b, " · 回读结论 %s", x.Verdict)
		}
		if x.Group != "" {
			fmt.Fprintf(&b, " · 控制组 %s", x.Group)
		}
		if x.RequestIDs != "" {
			fmt.Fprintf(&b, "\n      请求编号 %s", x.RequestIDs)
		}
		b.WriteByte('\n')
	}
	return b.String()
}
