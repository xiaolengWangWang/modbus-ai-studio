package ui

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"

	"modbus-ai-studio/internal/diag"
	"modbus-ai-studio/internal/modbus"
)

const qualityRTTCapacity = 1024

// Counts terminal attempts, not polling cycles. Diagnostic frames such as
// LATE_RESPONSE, UNEXPECTED and PARSE_ERROR cannot count as extra attempts.
// Connection generations are scoped to their original logical session.
type communicationQuality struct {
	profiler                                                       diag.LinkProfiler
	mu                                                             sync.Mutex
	success, timeout, checksum, exception, connection, nonstandard uint64
	cancelled, broadcasts, late, unexpected, malformed             uint64
	rtt                                                            [qualityRTTCapacity]time.Duration
	next, count                                                    int
}

func (q *communicationQuality) observe(p modbus.Packet) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if p.Dir == modbus.DirTX {
		switch {
		case p.Status == modbus.StatusConnectionError:
			q.connection++
			q.profiler.Observe(p.Slave, byte(p.Function), diag.LinkDisconnected, p.RTT, 0)
		case p.Status == modbus.StatusSent && p.Slave == 0 && p.Mode != modbus.ModeTCP && p.Mode != "":
			q.broadcasts++
		}
		return
	}
	if p.Dir != modbus.DirRX {
		return
	}
	switch p.Status {
	case modbus.StatusLate:
		q.late++
		q.profiler.Observe(p.Slave, byte(p.Function), diag.LinkLate, p.RTT, 0)
	case modbus.StatusUnexpected:
		q.unexpected++
		q.profiler.Observe(p.Slave, byte(p.Function), diag.LinkUnexpected, p.RTT, 0)
	case modbus.StatusParseError:
		q.malformed++
	default:
		// Only terminal results with a request identity enter the denominator.
		if p.RequestID == 0 {
			return
		}
		switch p.Status {
		case modbus.StatusSuccess:
			q.success++
			q.profiler.Observe(p.Slave, byte(p.Function), diag.LinkOK, p.RTT, 0)
			if p.RTT > 0 {
				q.rtt[q.next] = p.RTT
				q.next = (q.next + 1) % len(q.rtt)
				q.count = min(q.count+1, len(q.rtt))
			}
		case modbus.StatusTimeout:
			q.timeout++
			q.profiler.Observe(p.Slave, byte(p.Function), diag.LinkTimeout, p.RTT, 0)
		case modbus.StatusCRCError:
			q.checksum++
			q.profiler.Observe(p.Slave, byte(p.Function), diag.LinkChecksum, p.RTT, 0)
		case modbus.StatusException:
			q.exception++
			var ex *modbus.ExceptionError
			var code byte
			if errors.As(p.Err, &ex) && ex != nil {
				code = byte(ex.Code)
			}
			q.profiler.Observe(p.Slave, byte(p.Function), diag.LinkException, p.RTT, code)
		case modbus.StatusConnectionError:
			q.connection++
			q.profiler.Observe(p.Slave, byte(p.Function), diag.LinkDisconnected, p.RTT, 0)
		case modbus.StatusNonstandard:
			q.nonstandard++
			q.profiler.Observe(p.Slave, byte(p.Function), diag.LinkNonstandard, p.RTT, 0)
		case modbus.StatusCancelled:
			q.cancelled++
		}
	}
}

type qualitySnapshot struct {
	success, timeout, checksum, exception, connection, nonstandard uint64
	cancelled, broadcasts, late, unexpected, malformed             uint64
	samples                                                        int
	minRTT, maxRTT, meanRTT, p95RTT                                time.Duration
}

func (s qualitySnapshot) failed() uint64 {
	return s.timeout + s.checksum + s.exception + s.connection + s.nonstandard
}

func (s qualitySnapshot) completed() uint64 { return s.success + s.failed() }

func (q *communicationQuality) snapshot() qualitySnapshot {
	q.mu.Lock()
	s := qualitySnapshot{
		success: q.success, timeout: q.timeout, checksum: q.checksum,
		exception: q.exception, connection: q.connection, nonstandard: q.nonstandard,
		cancelled: q.cancelled, broadcasts: q.broadcasts, late: q.late,
		unexpected: q.unexpected, malformed: q.malformed, samples: q.count,
	}
	samples := slices.Clone(q.rtt[:q.count])
	q.mu.Unlock()
	if len(samples) == 0 {
		return s
	}
	slices.Sort(samples)
	var mean float64
	for i, value := range samples {
		mean += (float64(value) - mean) / float64(i+1)
	}
	s.minRTT, s.maxRTT, s.meanRTT = samples[0], samples[len(samples)-1], time.Duration(mean)
	s.p95RTT = samples[(95*len(samples)+99)/100-1] // nearest rank
	return s
}

func (s qualitySnapshot) report() string {
	rate, failureRate := "—", "—"
	if n := s.completed(); n != 0 {
		rate = fmt.Sprintf("%.2f%%", 100*float64(s.success)/float64(n))
		failureRate = fmt.Sprintf("%.2f%%", 100*float64(s.failed())/float64(n))
	}
	lines := []string{
		fmt.Sprintf("已完成请求尝试：%d", s.completed()),
		fmt.Sprintf("正常响应：%d · 成功率 %s", s.success, rate),
		fmt.Sprintf("失败：%d · 失败率 %s", s.failed(), failureRate),
		fmt.Sprintf("超时：%d · CRC/LRC 校验错误：%d", s.timeout, s.checksum),
		fmt.Sprintf("设备异常响应：%d · 连接错误：%d", s.exception, s.connection),
		fmt.Sprintf("非标准响应：%d", s.nonstandard),
		fmt.Sprintf("取消：%d · 无应答广播：%d（不计入成功率）", s.cancelled, s.broadcasts),
		fmt.Sprintf("晚到帧：%d · 不匹配帧：%d · 解析错误：%d（独立统计）", s.late, s.unexpected, s.malformed),
		"",
	}
	if s.samples == 0 {
		lines = append(lines, "正常响应耗时：暂无有效样本")
	} else {
		lines = append(lines,
			fmt.Sprintf("正常响应耗时（最近 %d 次，最多 %d 次）", s.samples, qualityRTTCapacity),
			fmt.Sprintf("最小 %s · 最大 %s", formatRTT(s.minRTT), formatRTT(s.maxRTT)),
			fmt.Sprintf("平均 %s · P95 %s", formatRTT(s.meanRTT), formatRTT(s.p95RTT)))
	}
	return strings.Join(lines, "\n")
}

func (ws *Workspace) showCommunicationQuality() {
	s := ws.session
	if s == nil {
		dialog.ShowInformation("通信质量统计", "请先连接设备，再查看当前会话的通信质量。", ws.win)
		return
	}
	body := widget.NewLabel("")
	body.Wrapping = fyne.TextWrapWord
	refresh := func() {
		if ws.closed || ws.session != s {
			body.SetText("原设备会话已结束，请关闭窗口后重新打开统计。")
			return
		}
		body.SetText(s.desc + "\n" + s.quality.snapshot().report() + "\n\n" + s.quality.profiler.Snapshot().Format(nil))
	}
	refresh()
	note := widget.NewLabel("统计当前主连接会话，含自动重连、采集及主连接上的控制和调试请求；每次重试单独计数。独立网络检测连接不纳入统计，未完成请求不纳入成功率。")
	note.Wrapping = fyne.TextWrapWord
	d := dialog.NewCustom("通信质量统计", "关闭", container.NewBorder(nil, container.NewVBox(note,
		container.NewHBox(widget.NewButton("刷新", refresh), widget.NewButton("复制统计", func() {
			refresh()
			ws.win.Clipboard().SetContent(body.Text)
		}))), nil, nil, container.NewVScroll(body)), ws.win)
	d.Resize(fyne.NewSize(660, 500))
	d.Show()
}
