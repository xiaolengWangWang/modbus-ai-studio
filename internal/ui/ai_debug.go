package ui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"
	"modbus-ai-studio/internal/ai"
	"modbus-ai-studio/internal/aidebug"
	"modbus-ai-studio/internal/control"
	"modbus-ai-studio/internal/modbus"
	"modbus-ai-studio/internal/regsearch"
)

type debugGrant struct {
	Verification control.Verification `json:"verification"`
	Slave        byte                 `json:"slave"`
	Address      uint16               `json:"offset"`
	Value        uint16               `json:"raw_value"`
	Function     modbus.FunctionCode  `json:"function"`
	Until        time.Time            `json:"expires"`
	used         bool
}

type debugRun struct {
	owner    *session
	client   *modbus.Client
	ui       *aiTool
	tools    *aidebug.Tools
	snapshot ai.Snapshot
	grant    *debugGrant
	steps    []string
	history  *debugHistory
	summary  string
	auto     *ai.ToolCall
}

var debugPanels = []string{"通信质量统计…", "诊断工作台…", "项目工作台…", "只读现场点检…", "功能码 / 数据类型 / 字节序调试…", "搜索站号…", "搜索站号与寄存器…", "检测寄存器", "检测结果对比…", "保存的结果…", "历史报文…", "选中测点实时趋势…", "打开趋势历史文件…", "导出到下游平台…", "导入点表…", "读取定义…", "智能轮询…", "读取诊断计数器…", "设置寄存器数据类型…", "自定义请求…", "响应超时…", "扫描串口参数…", "调整字节序…", "修改站号（Slave ID）…", "导出点表模板…", "新建读取窗口", "打开工作区…", "工作区另存为…"}

func (t *aiTool) confirmDebug() {
	if t.busy || t.closed || t.ws.closed {
		return
	}
	s := t.ws.session
	if s == nil || s.client == nil || s.lost != nil || s.ctx == nil {
		t.state.SetText("自主调试需要当前连接。离线证据仍可使用开始分析。")
		return
	}
	if strings.TrimSpace(t.key.Text) == "" {
		t.tabs.Select(t.settingsTab)
		t.state.SetText("请先设置 API Key")
		return
	}
	client := s.client
	initial := aidebug.Scope{From: 1, To: 1, Function: 3, Start: 0, End: 31}
	if w := t.target.read; w != nil {
		d := w.def
		initial = aidebug.Scope{From: int(d.Slave), To: int(d.Slave), Function: d.Function, Start: int(d.Start), End: int(d.Start) + d.Qty - 1}
	}
	var snap regsearch.Snapshot
	if r := t.ws.regSearch; r != nil && r.snapshot != nil {
		snap = r.snapshot()
	}
	if len(snap.Entries) > 0 && t.target.read == nil {
		e := snap.Entries[0]
		initial.From, initial.To, initial.Function = int(e.Slave), int(e.Slave), e.Area.ReadFunction()
		initial.Start, initial.End = int(e.Offset), int(e.Offset)
		for _, v := range snap.Entries {
			if v.Slave == e.Slave && v.Area == e.Area {
				initial.Start = min(initial.Start, int(v.Offset))
				initial.End = max(initial.End, int(v.Offset))
			}
		}
	}
	from, to, lo, hi := intEntry(initial.From), intEntry(initial.To), intEntry(initial.Start), intEntry(initial.End)
	fc := widget.NewSelect([]string{"01 线圈", "02 离散输入", "03 保持寄存器", "04 输入寄存器"}, nil)
	fc.SetSelectedIndex(int(initial.Function) - 1)
	values := widget.NewCheck("允许向 DeepSeek 发送候选数值及解码结果", nil)
	use := widget.NewCheck(fmt.Sprintf("使用当前寄存器搜索快照（%d 项，仅匹配授权范围）", len(snap.Entries)), nil)
	if len(snap.Entries) == 0 {
		use.Disable()
	} else {
		use.SetChecked(true)
	}
	history := widget.NewCheck("复查当前连接报文和日志，自动定位高频异常 02", nil)
	audit := widget.NewCheck("审核授权区内点表并发送问题摘要（不含点名）", nil)
	picker := newVerificationPicker(nil)
	picker.content.Hide()
	write := widget.NewCheck("另授权一次写入（单站 FC05 / FC06）", func(on bool) {
		if on {
			picker.content.Show()
		} else {
			picker.content.Hide()
		}
	})
	addr, val, ttl := widget.NewEntry(), widget.NewEntry(), intEntry(60)
	if t.ws.readOnly {
		write.Disable()
	}
	fields := []*widget.FormItem{
		widget.NewFormItem("连接", widget.NewLabel(s.desc)),
		widget.NewFormItem("范围", widget.NewLabel("最多 32 个站号 · 6 步 · 96 次只读请求 · 180 秒")),
		widget.NewFormItem("站号起止", container.NewGridWithColumns(2, from, to)), widget.NewFormItem("数据区", fc),
		widget.NewFormItem("偏移起止", container.NewGridWithColumns(2, lo, hi)),
		widget.NewFormItem("异常定位", history), widget.NewFormItem("点表审核", audit),
		widget.NewFormItem("本地寻点", use), widget.NewFormItem("数值授权", values),
		widget.NewFormItem("控制", write), widget.NewFormItem("写入参数", container.NewGridWithColumns(3, widget.NewLabel("偏移"), widget.NewLabel("原始值"), widget.NewLabel("有效秒数"), addr, val, ttl)),
		widget.NewFormItem("写入验证", picker.content),
		widget.NewFormItem("发送范围", widget.NewLabel("提问、授权参数、工具结果。写入生效后取消不会撤销。")),
	}
	dialog.ShowForm("自主调试 · 本次授权", "授权并开始", "取消", fields, func(ok bool) {
		if !ok || t.busy || t.closed || t.ws.session != s || s.client != client || s.ctx.Err() != nil || s.lost != nil {
			return
		}
		parse := func(e *widget.Entry) int {
			v, err := strconv.Atoi(strings.TrimSpace(e.Text))
			if err != nil {
				return -1
			}
			return v
		}
		scope := aidebug.Scope{From: parse(from), To: parse(to), Function: modbus.FunctionCode(fc.SelectedIndex() + 1), Start: parse(lo), End: parse(hi), Values: values.Checked}
		if !scope.Valid() {
			t.state.SetText("站号应为 1–255，最多连续 32 个。偏移应为 0–65535，起点不能大于终点。")
			return
		}
		d := &debugRun{owner: s, client: client, ui: t, tools: aidebug.New(scope, client)}
		if write.Checked {
			pos, n, seconds := parse(addr), parse(val), parse(ttl)
			if t.ws.writeSessionError(s) != nil || scope.From != scope.To || (scope.Function != 1 && scope.Function != 3) || pos < scope.Start || pos > scope.End || n < 0 || n > 65535 || (scope.Function == 1 && n > 1) || seconds < 1 || seconds > 180 {
				t.state.SetText("写入仅允许单站、授权区内的线圈 0/1 或保持寄存器 0–65535，有效期 1–180 秒。")
				return
			}
			fn := modbus.FuncWriteSingleRegister
			if scope.Function == 1 {
				fn = modbus.FuncWriteSingleCoil
			}
			v, e := picker.value(control.Target{Address: uint16(pos), Type: modbus.TypeUint16, Area: modbus.AreaOf(scope.Function)})
			if e != nil {
				t.state.SetText(e.Error())
				return
			}
			if v.Mode == control.Feedback && (int(v.Address) < scope.Start || int(v.Address) > scope.End) {
				t.state.SetText("反馈偏移必须在本次授权范围内")
				return
			}
			d.grant = &debugGrant{Verification: v, Slave: byte(scope.From), Address: uint16(pos), Value: uint16(n), Function: fn, Until: time.Now().Add(time.Duration(seconds) * time.Second)}
		}
		d.initHistory(currentRecorder(), scope)
		local := scope.Values && use.Checked
		if local {
			d.tools.AddPoints(snap.Entries)
		}
		data, _ := json.Marshal(map[string]any{"scope": scope, "local_snapshot": local, "one_write": d.grant, "allowed_panels": debugPanels})
		d.snapshot = ai.Snapshot{ID: fmt.Sprintf("debug-%d", time.Now().UnixNano()), Source: "自主调试", CapturedAt: time.Now().Format(time.RFC3339Nano), Evidence: []ai.Evidence{{ID: "E1", Kind: "debug_scope", Data: data}}}
		d.prepareReview(t.ws, scope, history.Checked, audit.Checked)
		t.startAnalysis(false, d)
	}, t.win)
}

// UI state is read only on the event thread. The client is pinned at consent.
func (d *debugRun) check(ctx context.Context, a ai.ToolCall) error {
	done := make(chan error, 1)
	uiDo(func() {
		t := d.ui
		ws := t.ws
		if ctx.Err() != nil || t.closed || ws.closed || ws.session != d.owner || d.owner.client != d.client || d.owner.lost != nil || ws.probeRunning || ws.scanRunning {
			done <- errors.New("连接或工作区状态已变化，停止调试")
			return
		}
		if a.Tool == "apply" {
			if err := ws.writeSessionError(d.owner); err != nil {
				done <- err
				return
			}
		}
		t.state.SetText(fmt.Sprintf("自主调试 · 第 %d 步 · %s", len(d.steps)+1, a.Tool))
		if a.Tool == "panel" {
			for _, name := range debugPanels {
				if name != a.Panel {
					continue
				}
				for _, menu := range ws.win.MainMenu().Items {
					for _, item := range menu.Items {
						if item.Label == name && !item.Disabled && item.Action != nil && !ws.dialogOpen() {
							item.Action()
							done <- nil
							return
						}
					}
				}
			}
			done <- errors.New("当前面板不可用")
			return
		}
		done <- nil
	})
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (d *debugRun) run(ctx context.Context, a ai.ToolCall) (result any, err error) {
	if !a.Valid() {
		return nil, errors.New("工具参数无效")
	}
	if h := d.history; h != nil {
		h.beginStep(a)
		defer func() { h.finishStep(err) }()
	}
	if err := d.check(ctx, a); err != nil {
		return nil, err
	}
	label := a.Tool
	if a.Offset != nil {
		if a.Tool == "stations" {
			scope := d.tools.Scope()
			label += fmt.Sprintf(" · 授权站号 %d", scope.From)
			if scope.From != scope.To {
				label += fmt.Sprintf("–%d", scope.To)
			}
		} else {
			label += fmt.Sprintf(" · Slave %d", a.Slave)
		}
		label += fmt.Sprintf(" · 偏移 %d · 数量 %d", *a.Offset, a.Count)
	}
	d.steps = append(d.steps, fmt.Sprintf("T%d · %s", len(d.steps)+1, label))
	if a.Tool == "panel" {
		return map[string]string{"opened": a.Panel}, nil
	}
	if !d.ui.ws.pollGate.TryRLock() {
		return nil, errors.New("其他检测占用连接，请稍后再试")
	}
	defer d.ui.ws.pollGate.RUnlock()
	if a.Tool == "apply" {
		g := d.grant
		if !g.consume(ctx, time.Now()) {
			return nil, errors.New("本轮未授权写入、已使用或已过期")
		}
		target := control.Target{Slave: g.Slave, Address: g.Address, Function: g.Function, Type: modbus.TypeUint16, ReadOrder: modbus.OrderAB, Area: modbus.AreaHoldingRegisters, Scaling: modbus.Scaling{Scale: 1}}
		if g.Function == modbus.FuncWriteSingleCoil {
			target.Area = modbus.AreaCoils
		}
		sub, cancel := context.WithDeadline(ctx, g.Until)
		defer cancel()
		rep := control.VerifyWith(sub, d.client, target, []uint16{g.Value}, control.DefaultSchedule, g.Verification)
		if h := d.history; h != nil {
			h.step.Group = rep.GroupID
			h.step.Verdict = string(rep.Result)
		}
		d.steps[len(d.steps)-1] += fmt.Sprintf(" · Slave %d FC%02d 偏移 %d 原始值 %d · %s", g.Slave, byte(g.Function), g.Address, g.Value, resultTitle[rep.Result])
		if g.Verification.Mode != control.Original {
			d.steps[len(d.steps)-1] += " · " + g.Verification.Description() + " · " + rep.Hint
			if g.Verification.Mode == control.Feedback {
				for _, rb := range rep.Readbacks {
					if rb.Err == nil {
						d.steps[len(d.steps)-1] += fmt.Sprintf(" · %d ms 反馈 %d", rb.At.Milliseconds(), rb.Registers[0])
					}
				}
			}
		}
		uiDo(func() {
			if !d.ui.closed {
				d.ui.state.SetText(resultTitle[rep.Result])
			}
		})
		return map[string]any{"result": rep.Result, "readbacks": len(rep.Readbacks)}, nil
	}
	return d.tools.Run(ctx, a)
}
func (d *debugRun) report() string {
	return "## 本地复核结果\n\n" + d.historyNote() + d.summary + d.tools.Report() + "\n\n## 工具调用记录\n\n" + strings.Join(d.steps, "\n")
}

func (g *debugGrant) consume(ctx context.Context, now time.Time) bool {
	if g == nil || g.used || g.Slave == 0 || ctx.Err() != nil || !now.Before(g.Until) {
		return false
	}
	if g.Function != modbus.FuncWriteSingleRegister && (g.Function != modbus.FuncWriteSingleCoil || g.Value > 1) {
		return false
	}
	g.used = true
	return true
}
