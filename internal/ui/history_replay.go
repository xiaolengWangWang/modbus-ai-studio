package ui

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"
	"modbus-ai-studio/internal/recorder"
)

// openFaultReplay assembles a chronological view of one archived session.
func (ws *Workspace) openFaultReplay(parent fyne.Window, path string, session recorder.Session) {
	r := currentRecorder()
	if r == nil {
		return
	}
	center := widget.NewEntry()
	center.SetPlaceHolder("2006-01-02 15:04:05")
	center.SetText(session.Start.Local().Format("2006-01-02 15:04:05"))
	minutes := widget.NewEntry()
	minutes.SetText("5")
	type line struct {
		t    time.Time
		text string
	}
	var timeline []line
	detail := widget.NewLabel("选择事件查看完整内容。")
	detail.Wrapping = fyne.TextWrapWord
	lineText := func(l line) string { return l.t.Local().Format("2006-01-02 15:04:05.000000") + "  " + l.text }
	output := widget.NewList(
		func() int { return len(timeline) },
		func() fyne.CanvasObject {
			label := widget.NewLabel("")
			label.Truncation = fyne.TextTruncateEllipsis
			return label
		},
		func(id widget.ListItemID, obj fyne.CanvasObject) {
			if id >= 0 && id < len(timeline) {
				obj.(*widget.Label).SetText(lineText(timeline[id]))
			}
		},
	)
	status := widget.NewLabel("输入故障时间与前后分钟数，点击回看。")
	runButton := widget.NewButton("回看", nil)
	closed := false
	index, generation := 0, 0
	playing, selecting := false, false
	var timer *time.Timer
	position := widget.NewLabel("0 / 0")
	play := widget.NewButton("播放", nil)
	play.Disable()
	prev, next := widget.NewButton("上一步", nil), widget.NewButton("下一步", nil)
	prev.Disable()
	next.Disable()
	speed := widget.NewSelect([]string{"0.5x", "1x", "2x", "5x", "10x"}, nil)
	speed.SetSelected("1x")
	stop := func() {
		generation++
		playing = false
		if timer != nil { timer.Stop(); timer = nil }
		play.SetText("播放")
	}
	selectAt := func(i int) {
		if len(timeline) == 0 { return }
		index = max(0, min(i, len(timeline)-1))
		selecting = true
		output.Select(index)
		selecting = false
		detail.SetText(lineText(timeline[index]))
		position.SetText(fmt.Sprintf("%d / %d", index+1, len(timeline)))
		if index == 0 { prev.Disable() } else { prev.Enable() }
		if index+1 >= len(timeline) { next.Disable() } else { next.Enable() }
	}
	output.OnSelected = func(id widget.ListItemID) {
		if selecting || id < 0 || id >= len(timeline) || runButton.Disabled() { return }
		stop()
		selectAt(id)
	}
	var schedule func()
	schedule = func() {
		if !playing || closed || index+1 >= len(timeline) { stop(); return }
		factor, _ := strconv.ParseFloat(strings.TrimSuffix(speed.Selected, "x"), 64)
		delay := replayInterval(timeline[index+1].t.Sub(timeline[index].t), factor)
		token := generation
		timer = time.AfterFunc(delay, func() {
			uiDo(func() {
				if closed || !playing || generation != token { return }
				selectAt(index+1)
				schedule()
			})
		})
	}
	play.OnTapped = func() {
		if playing { stop(); return }
		if len(timeline) == 0 { return }
		if index == len(timeline)-1 { selectAt(0) }
		generation++
		playing = true
		play.SetText("暂停")
		schedule()
	}
	prev.OnTapped = func() { stop(); selectAt(index-1) }
	next.OnTapped = func() { stop(); selectAt(index+1) }
	speed.OnChanged = func(string) {
		if playing { stop(); playing = true; play.SetText("暂停"); schedule() }
	}
	run := func() {
		t, err := time.ParseInLocation("2006-01-02 15:04:05", strings.TrimSpace(center.Text), time.Local)
		if err != nil {
			status.SetText("时间格式应为 2006-01-02 15:04:05")
			return
		}
		n, err := strconv.Atoi(strings.TrimSpace(minutes.Text))
		if err != nil || n < 0 || n > 1440 {
			status.SetText("前后分钟数须为 0–1440")
			return
		}
		stop()
		play.Disable()
		prev.Disable()
		next.Disable()
		status.SetText("正在读取…")
		runButton.Disable()
		go func() {
			const limit = 100000
			start, end := t.Add(-time.Duration(n)*time.Minute), t.Add(time.Duration(n)*time.Minute)
			ps, truncated, e1 := r.PacketsRangeFile(path, session.ID, start, end, limit)
			es, e2 := r.EventsFile(path, session.ID)
			var lines []line
			include := func(x time.Time) bool { return !x.Before(start) && !x.After(end) }
			if include(session.Start) {
				lines = append(lines, line{session.Start, "会话开始 · " + session.Target})
			}
			if !session.End.IsZero() && include(session.End) {
				lines = append(lines, line{session.End, "会话结束"})
			}
			for _, e := range es {
				if include(e.Time) {
					lines = append(lines, line{e.Time, fmt.Sprintf("日志 %s · %s", e.Kind, e.Detail)})
				}
			}
			for _, p := range ps {
				if include(p.Time) {
					lines = append(lines, line{p.Time, fmt.Sprintf("报文 %s %s Slave %d FC %d Offset %d 数量 %d · % X", p.Dir, p.Status, p.Slave, p.Function, p.Address, p.Count, p.Raw)})
				}
			}
			sort.SliceStable(lines, func(i, j int) bool { return lines[i].t.Before(lines[j].t) })
			uiDo(func() {
				if closed {
					return
				}
				runButton.Enable()
				if e1 != nil || e2 != nil {
					status.SetText(fmt.Sprintf("读取失败：%v %v", e1, e2))
					return
				}
				output.UnselectAll()
				timeline = lines
				output.Refresh()
				output.ScrollToTop()
				index = 0
				if len(timeline) > 0 {
					play.Enable()
					selectAt(0)
				} else {
					detail.SetText("没有匹配事件。")
					position.SetText("0 / 0")
				}
				status.SetText(fmt.Sprintf("%d 条；所选时间段最多显示前 %d 条报文%s", len(lines), limit, map[bool]string{true: "（已截断，请缩小时间范围）"}[truncated]))
			})
		}()
	}
	runButton.OnTapped = run
	body := container.NewBorder(container.NewVBox(widget.NewLabel("故障时间（本地时间）"), center, widget.NewLabel("故障前后分钟数"), minutes, runButton, status, container.NewHBox(prev, play, next, speed, position), widget.NewLabel("仅离线显示；单步等待 20ms–5s，不发送任何报文。")), detail, nil, nil, output)
	d := dialog.NewCustom("离线故障回看", "关闭", body, parent)
	d.SetOnClosed(func() { closed = true; stop() })
	d.Resize(fyne.NewSize(900, 650))
	d.Show()
}

// replayInterval caps long idle gaps to keep playback usable. No transport is involved.
func replayInterval(gap time.Duration, speed float64) time.Duration {
	if speed < 0.5 || speed > 10 { speed = 1 }
	return time.Duration(max(float64(20*time.Millisecond), min(float64(5*time.Second), float64(gap)/speed)))
}
