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
func (ws *Workspace) openFaultReplay(path string, session recorder.Session) {
	r := currentRecorder()
	if r == nil {
		return
	}
	center := widget.NewEntry()
	center.SetPlaceHolder("2006-01-02 15:04:05")
	center.SetText(session.Start.Local().Format("2006-01-02 15:04:05"))
	minutes := widget.NewEntry()
	minutes.SetText("5")
	output := widget.NewMultiLineEntry()
	output.SetMinRowsVisible(18)
	output.Disable()
	status := widget.NewLabel("输入故障时间与前后分钟数，点击回看。")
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
		status.SetText("正在读取…")
		go func() {
			const limit = 100000
			start, end := t.Add(-time.Duration(n)*time.Minute), t.Add(time.Duration(n)*time.Minute)
			ps, truncated, e1 := r.PacketsRangeFile(path, session.ID, start, end, limit)
			es, e2 := r.EventsFile(path, session.ID)
			type line struct {
				t    time.Time
				text string
			}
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
			var b strings.Builder
			for _, l := range lines {
				fmt.Fprintf(&b, "%s  %s\n", l.t.Local().Format("2006-01-02 15:04:05.000000"), l.text)
			}
			uiDo(func() {
				if e1 != nil || e2 != nil {
					status.SetText(fmt.Sprintf("读取失败：%v %v", e1, e2))
					return
				}
				output.SetText(b.String())
				status.SetText(fmt.Sprintf("%d 条；所选时间段最多显示前 %d 条报文%s", len(lines), limit, map[bool]string{true: "（已截断，请缩小时间范围）"}[truncated]))
			})
		}()
	}
	body := container.NewBorder(container.NewVBox(widget.NewLabel("故障时间（本地时间）"), center, widget.NewLabel("故障前后分钟数"), minutes, widget.NewButton("回看", run), status), nil, nil, nil, output)
	d := dialog.NewCustom("离线故障回看", "关闭", body, ws.win)
	d.Resize(fyne.NewSize(900, 650))
	d.Show()
}
