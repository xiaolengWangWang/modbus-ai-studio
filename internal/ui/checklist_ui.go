package ui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"

	"modbus-ai-studio/internal/diag"
	"modbus-ai-studio/internal/modbus"
)

func (ws *Workspace) checklistSamples(all bool) ([]diag.ChecklistSample, string) {
	scope := "当前窗口"
	if all {
		scope = "全部读取窗口"
	}
	current := ws.current()
	var samples []diag.ChecklistSample
	for i, w := range ws.windows {
		if !all && w != current {
			continue
		}
		items, last, _ := w.diagnosticItems()
		name := strings.TrimSpace(fmt.Sprintf("窗口 %d %s", i+1, w.def.Name))
		for _, item := range items {
			s := diag.ChecklistSample{Window: name, Point: item, LastOK: last, Scan: w.def.Scan}
			index := int(item.Key.Offset) - int(w.def.Start)
			if index >= 0 && index < w.def.Qty && w.valueFormat(index).kind == kindPoint {
				if p, ok := ws.points.Get(w.def.area(), item.Key.Offset); ok {
					s.Enum = p.Enum
					s.Low, s.High, s.HasLimits = p.Limits()
				}
			}
			samples = append(samples, s)
			if !w.def.usesPoints() {
				continue
			}
			for _, bit := range ws.points.Bits(w.def.area(), item.Key.Offset) {
				child := diag.ChecklistSample{Window: name, LastOK: last, Scan: w.def.Scan, Enum: bit.Enum}
				child.Point = diag.SnapshotItem{Key: item.Key, DataType: string(bit.Type), Unit: bit.Unit, Quality: item.Quality}
				child.Point.Key.Name = strings.TrimSpace(bit.Ref() + " " + bit.Name)
				if len(item.RawRegs) > 0 {
					child.Point.RawRegs = item.RawRegs[:1:1]
					value, _, err := bit.Value(child.Point.RawRegs)
					if err != nil {
						child.Point.Quality = err.Error()
					} else {
						child.Point.HasNumeric = true
						child.Point.NumericValue = value
						child.Point.ScaledText, _, _ = bit.Text(child.Point.RawRegs)
					}
				}
				samples = append(samples, child)
			}
		}
	}
	return samples, scope
}

func (ws *Workspace) showChecklist() {
	var report diag.ChecklistReport
	var visible []int
	summary := widget.NewLabel("")
	summary.Wrapping = fyne.TextWrapWord
	detail := widget.NewLabel("选择一行查看完整读数和原因。")
	detail.Wrapping = fyne.TextWrapWord
	list := widget.NewList(func() int { return len(visible) }, func() fyne.CanvasObject {
		l := widget.NewLabel("")
		l.Truncation = fyne.TextTruncateEllipsis
		return l
	}, func(id widget.ListItemID, obj fyne.CanvasObject) {
		obj.(*widget.Label).SetText(report.Rows[visible[id]].Text())
	})
	list.OnSelected = func(id widget.ListItemID) { detail.SetText(report.Rows[visible[id]].Text()) }
	all := widget.NewCheck("全部读取窗口", nil)
	status := widget.NewSelect([]string{"全部", "仅失败", "仅预警", "仅通过"}, nil)
	status.SetSelectedIndex(0)
	zero := widget.NewCheck("零值预警", nil)
	stuck := widget.NewCheck("死值预警", nil)
	filter := func() {
		list.UnselectAll()
		visible = visible[:0]
		for i, row := range report.Rows {
			if status.Selected == "全部" || row.Status == strings.TrimPrefix(status.Selected, "仅") {
				visible = append(visible, i)
			}
		}
		detail.SetText("选择一行查看完整读数和原因。")
		if len(visible) == 0 {
			detail.SetText("当前条件下没有点位。")
		}
		list.Refresh()
		list.ScrollToTop()
	}
	save := func(ext string) {
		name := "checklist-" + report.GeneratedAt.Local().Format("20060102-150405") + ext
		var data []byte
		switch ext {
		case ".md":
			data = []byte(report.Markdown())
		case ".html":
			data = []byte(report.HTML())
		case ".csv":
			data = report.CSV()
		}
		ws.saveDiagnosticFile(name, data)
	}
	md := widget.NewButton("导出 Markdown", func() { save(".md") })
	html := widget.NewButton("导出 HTML", func() { save(".html") })
	csv := widget.NewButton("导出 CSV", func() { save(".csv") })
	var samples []diag.ChecklistSample
	var scope string
	var now time.Time
	var source *session
	evaluate := func() {
		report = diag.EvaluateChecklist(now, scope, samples, diag.ChecklistOptions{WarnZero: zero.Checked, WarnUnchanged: stuck.Checked})
		summary.SetText(now.Format("15:04:05") + " · " + scope + " · " + report.Summary() + "\n数据指纹 SHA-256 · " + report.PayloadSHA256)
		for _, b := range []*widget.Button{md, html, csv} {
			if len(report.Rows) == 0 {
				b.Disable()
			} else {
				b.Enable()
			}
		}
		filter()
	}
	refresh := func() {
		next, label := ws.checklistSamples(all.Checked)
		if source == ws.session && scope == label {
			markUnchanged(next, samples)
		}
		samples, scope, now, source = next, label, time.Now(), ws.session
		evaluate()
	}
	all.OnChanged = func(bool) { refresh() }
	status.OnChanged = func(string) { filter() }
	zero.OnChanged = func(bool) { evaluate() }
	stuck.OnChanged = func(bool) { evaluate() }
	refresh()
	note := widget.NewLabel("仅读取缓存，不发包。死值预警比较两次点检间不同采样的读数。地址从 0 开始，导出含筛选前全部读数和故障信息。")
	note.Wrapping = fyne.TextWrapWord
	info := container.NewVScroll(summary)
	info.SetMinSize(fyne.NewSize(0, 88))
	head := container.NewVBox(container.NewHBox(all, zero, stuck, status, widget.NewButton("重新点检", refresh)), info)
	details := container.NewVScroll(detail)
	details.SetMinSize(fyne.NewSize(0, 60))
	footer := container.NewVBox(details, note, container.NewHBox(html, md, csv))

	d := dialog.NewCustom("只读现场点检", "关闭", container.NewBorder(head, footer, nil, nil, list), ws.win)
	size := ws.win.Canvas().Size()
	d.Resize(fyne.NewSize(min(880, size.Width*0.94), min(580, size.Height*0.92)))
	d.Show()
}

// Never treat repeated views of the same cached sample as a dead value.
func markUnchanged(next, prev []diag.ChecklistSample) {
	type key struct {
		window string
		point  diag.PointKey
	}
	last := make(map[key]diag.ChecklistSample, len(prev))
	for _, s := range prev {
		last[key{s.Window, s.Point.Key}] = s
	}
	for i, s := range next {
		old, ok := last[key{s.Window, s.Point.Key}]
		next[i].Unchanged = false
		if !ok || old.Point.Quality != "ok" || s.Point.Quality != "ok" || old.LastOK.IsZero() || !s.LastOK.After(old.LastOK) || old.Point.DataType != s.Point.DataType {
			continue
		}
		// A register bit shares its raw word with unrelated signals.
		if s.Point.DataType == string(modbus.TypeBool) && old.Point.HasNumeric && s.Point.HasNumeric {
			next[i].Unchanged = old.Point.NumericValue == s.Point.NumericValue
			continue
		}
		next[i].Unchanged = old.Point.ScaledText == s.Point.ScaledText && len(s.Point.RawRegs) > 0 && slices.Equal(old.Point.RawRegs, s.Point.RawRegs)
	}
}
