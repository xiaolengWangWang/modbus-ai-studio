package ui

import (
	"fmt"
	"path/filepath"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/storage"
	"fyne.io/fyne/v2/widget"
	"modbus-ai-studio/internal/probe"
)

// openProbeCompare compares the request detail accompanying two reports.
func (ws *Workspace) openProbeCompare() {
	var before, after []probe.JSONLEntry
	label := widget.NewLabel("请选择两份检测报告对应的 JSONL 请求明细。")
	label.Wrapping = fyne.TextWrapWord
	result := widget.NewMultiLineEntry()
	result.Wrapping = fyne.TextWrapOff
	result.SetMinRowsVisible(18)
	result.Disable()
	var names [2]string
	update := func() {
		label.SetText(fmt.Sprintf("之前：%s\n之后：%s", names[0], names[1]))
		if len(before) == 0 || len(after) == 0 {
			return
		}
		var b strings.Builder
		b.WriteString("相同 Slave、功能码、地址、数量和读取阶段的最后一次请求对比；缺失表示未观察到。批量成功不等于单地址可读。\n\n")
		for _, row := range probe.CompareRequests(before, after) {
			format := func(e *probe.JSONLEntry) string {
				if e == nil {
					return "未观察到"
				}
				s := fmt.Sprintf("%s %.2f ms", e.Result, e.DurationMS)
				if e.Error != "" {
					s += " (" + e.Error + ")"
				}
				return s
			}
			delta := ""
			if row.Before != nil && row.After != nil {
				delta = fmt.Sprintf("，耗时变化 %+.2f ms", row.After.DurationMS-row.Before.DurationMS)
			}
			fmt.Fprintf(&b, "Slave %d FC %d Offset %d 数量 %d [%s]：%s → %s%s\n", row.Key.Slave, row.Key.Function, row.Key.Address, row.Key.Quantity, row.Key.Phase, format(row.Before), format(row.After), delta)
		}
		result.SetText(b.String())
	}
	pick := func(first bool) {
		d := dialog.NewFileOpen(func(rc fyne.URIReadCloser, err error) {
			if err != nil {
				dialog.ShowError(err, ws.win)
				return
			}
			if rc == nil {
				return
			}
			defer rc.Close()
			entries, err := probe.ReadJSONL(rc)
			if err != nil {
				dialog.ShowError(err, ws.win)
				return
			}
			name := filepath.Base(rc.URI().Path())
			if first {
				before = entries
				names[0] = name
			} else {
				after = entries
				names[1] = name
			}
			update()
		}, ws.win)
		d.SetFilter(storage.NewExtensionFileFilter([]string{".jsonl"}))
		d.Show()
	}
	body := container.NewBorder(container.NewVBox(label, container.NewHBox(widget.NewButton("选择之前的 JSONL…", func() { pick(true) }), widget.NewButton("选择之后的 JSONL…", func() { pick(false) }), widget.NewButton("复制对比", func() { ws.app.Clipboard().SetContent(result.Text) }))), nil, nil, nil, result)
	d := dialog.NewCustom("检测结果对比", "关闭", body, ws.win)
	d.Resize(fyne.NewSize(900, 600))
	d.Show()
}
