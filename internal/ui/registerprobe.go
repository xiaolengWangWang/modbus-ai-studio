package ui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"modbus-ai-studio/internal/modbus"
	"modbus-ai-studio/internal/probe"
)

func probeOffset(text string) (uint16, error) {
	text = strings.TrimSpace(text)
	base := 10
	if strings.HasPrefix(strings.ToLower(text), "0x") {
		text, base = text[2:], 16
	}
	n, err := strconv.ParseUint(text, base, 16)
	if err != nil {
		return 0, errors.New("起始 Offset 应为 0–65535，也可输入十六进制，例如 0x015A")
	}
	return uint16(n), nil
}

func (ws *Workspace) runRegisterProbe(w *readWindow, d readDef) {
	ws.runRegisterProbeMode(w, d, probeAuto, nil)
}

// runRegisterProbeMode 按检测方式检测 d；按点表分段时 segs 是各段。检测期间暂停这个连接上的轮询。
func (ws *Workspace) runRegisterProbeMode(w *readWindow, d readDef, mode probeMode, segs []probeSegment) {
	if ws.probeRunning || ws.closed {
		return
	}
	if ws.scanRunning {
		ws.probePanel.setError("正在搜索站号，请先等待搜索结束或停止后再检测寄存器")
		ws.revealProbeTab()
		return
	}
	s := ws.session
	cfg, err := ws.probeConfig()
	if err != nil {
		ws.probePanel.setError(err.Error())
		ws.revealProbeTab()
		return
	}
	if err := validateProbeDef(d); err != nil {
		ws.probePanel.setError(err.Error())
		ws.revealProbeTab()
		return
	}
	ws.probeRunning = true
	// Pause polling on this connection and remember only windows we paused.
	// Existing paused windows stay paused on success, stop, or error.
	var resume []*readWindow
	for _, x := range ws.windows {
		if !x.paused {
			resume = append(resume, x)
			x.setPaused(true)
		}
	}
	parent := context.Background()
	var reconnectDone <-chan struct{}
	if s != nil {
		parent = s.ctx
		if !cfg.mode.Serial() {
			reconnectDone = s.reconnectDone
			if s.reconnectCancel != nil {
				s.reconnectCancel()
			}
			s.client.Close()
		}
	}
	ctx, cancel := context.WithCancel(parent)
	ws.probeCancel = cancel
	if s == nil {
		ws.setInputsEnabled(false)
		ws.timeoutE.Disable()
		ws.connBtn.Disable()
	}
	ws.refreshStatus()
	total := d.Qty // 进度按寄存器数；按点表分段时只算点占的寄存器，逐点独立验证按请求数
	unit := "已检测 %d / %d"
	switch mode {
	case probePoints:
		total = 0
		for _, sg := range segs {
			total += sg.N
		}
	case probeEachPoint:
		total = len(segs)
		for _, sg := range segs {
			total += len(sg.Points)
		}
		unit = "已发请求 %d / %d（先整段，后逐点）"
	case probeQuick:
		total = (d.Qty+d.maxQty()-1)/d.maxQty() + quickBudget
		unit = "已发请求 %d / 最多 %d（先批量，后抽查）"
	}
	title := map[probeMode]string{probeAuto: "定位异常地址", probeSingle: "逐个寄存器", probePoints: "按点表分段", probeEachPoint: "逐点独立验证", probeQuick: "快速排查"}[mode]
	// 检测记录：每条请求和等待期间收到的原始帧，导出报告用
	run := &probeRun{Mode: mode, Def: probeDef(d), Timeout: cfg.timeout, Started: time.Now(), Log: newProbeLog(), Recorded: currentRecorder() != nil}
	if s != nil {
		run.Target = modeName[s.mode] + " " + s.desc
	} else {
		run.Target = modeName[cfg.mode] + " " + cfg.target
	}
	for _, sg := range segs {
		run.Points = append(run.Points, sg.Points...)
	}
	ws.probeLog.Store(run.Log)
	pts := ws.points // 换点表时整张替换，不会就地修改，后台可以直接读
	ws.probePanel.showRunning(title, d, total, fmt.Sprintf(unit, 0, total))
	ws.revealProbeTab()
	go func() {
		defer cancel()
		if reconnectDone != nil {
			select {
			case <-reconnectDone:
			case <-ctx.Done():
			}
		}
		rechecking := false
		lastProgress := 0 // 以下状态只在 UI 线程读写。
		progress := func(n int) {
			uiDo(func() {
				if !ws.closed && ctx.Err() == nil && !rechecking {
					lastProgress = n
					text := fmt.Sprintf(unit, n, total)
					if !mode.UsesPoints() && n > 0 { // 分段检测不按地址顺序推进，不显示当前地址
						text += " · " + modbus.Reference(d.area(), d.Start+uint16(n-1))
					}
					ws.probePanel.updateProgress(n, text+"\n"+progressText(float64(n)/float64(max(1, total)), run.Started))
				}
			})
		}
		var res []int8
		var checks []pointCheck
		var quick *quickResult
		var stopErr error
		waiting := func(waiting bool) {
			uiDo(func() {
				if ws.closed || ctx.Err() != nil {
					return
				}
				if waiting {
					ws.probePanel.updateStatus(fmt.Sprintf(unit, lastProgress, total) + " · 设备离线，等待自动重连…（可停止）")
				} else if rechecking {
					ws.probePanel.updateStatus("连接已恢复，继续复核未响应地址…")
				} else {
					ws.probePanel.updateStatus(fmt.Sprintf(unit, lastProgress, total) + " · 连接已恢复，继续检测…")
				}
			})
		}
		var client probeClient
		var network *probe.NetClient
		if cfg.mode.Serial() {
			client = &sessionProbeClient{ws: ws, session: s, waiting: waiting}
		} else {
			if s != nil {
				// Give a single-client device time to release the main socket.
				// A cancelled context prevents the probe from issuing any request.
				_ = waitProbeHandoff(ctx)
			}
			network = newNetworkProbeClient(cfg, ws, waiting)
			defer network.Close()
			client = network
		}
		client = loggedProbe{Client: client, Log: run.Log}
		switch mode {
		case probeAuto:
			res, stopErr = probeLocate(ctx, client, d, progress, func(offset int) {
				uiDo(func() {
					if !ws.closed && ctx.Err() == nil {
						rechecking = true
						ws.probePanel.updateStatus(fmt.Sprintf("初检完成，正在复核未响应地址 · %s", modbus.Reference(d.area(), d.Start+uint16(offset))))
					}
				})
			})
		case probeEachPoint:
			checks, stopErr = checkEachPoint(ctx, client, d, segs, progress)
		case probeQuick:
			quick, stopErr = quickCheckRange(ctx, client, d, pts, quickBudget, progress)
		default:
			res, stopErr = probeUnits(ctx, client, d, mode, segs, progress)
		}
		if ctx.Err() != nil && stopErr == nil {
			stopErr = context.Canceled
		}
		if network != nil {
			network.Close()
		}
		ws.probeLog.CompareAndSwap(run.Log, nil)
		run.Finished, run.StopErr = time.Now(), stopErr
		if quick != nil {
			for _, u := range quick.Units {
				if u.P != nil {
					run.Points = append(run.Points, *u.P)
				}
			}
		}
		uiDo(func() {
			ws.probeRunning = false
			ws.probeCancel = nil
			if network != nil {
				ws.restoreProbeSession(s)
			}
			if ws.closed {
				return
			}
			ws.probePanel.finishRunning()
			if ws.session == nil {
				ws.setInputsEnabled(true)
				ws.timeoutE.Enable()
				ws.connBtn.Enable()
			}
			for _, x := range resume {
				if slices.Contains(ws.windows, x) {
					x.setPaused(false)
				}
			}
			for _, x := range ws.windows {
				x.start()
			}
			ws.refreshStatus()
			if ws.session != s || !slices.Contains(ws.windows, w) {
				w = nil
			}
			switch mode {
			case probeEachPoint:
				ws.showPointCheckResult(d, checks, segs, stopErr, run, false)
			case probeQuick:
				ws.showQuickResult(d, quick, stopErr, run, false)
			default:
				ws.showProbeRun(w, d, res, stopErr, run, false, segs...)
			}
		})
	}()
}

func validateProbeDef(d readDef) error { return probe.Validate(probeDef(d)) }
