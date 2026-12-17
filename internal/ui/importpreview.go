package ui

import (
	"fmt"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"
)

func (ws *Workspace) showPointImportPreview(name string, imp pointImport) {
	ws.importPreview = true
	d := dialog.NewCustomConfirm("点表导入预检", "应用点表", "取消", pointPreview(name, imp), func(apply bool) {
		if apply && !ws.closed {
			ws.showImportResult(ws.applyImport(imp))
		}
	}, ws.win)
	d.SetOnClosed(func() { ws.importPreview = false })
	d.Resize(fyne.NewSize(650, 380))
	d.Show()
}

func pointPreview(name string, imp pointImport) fyne.CanvasObject {
	summary := widget.NewLabel(fmt.Sprintf("%s · %s · 可导入 %d 个点，跳过 %d 行", name, imp.Format, len(imp.Points), len(imp.Skipped)))
	summary.Wrapping = fyne.TextWrapWord
	notes := append(append([]string(nil), imp.Skipped...), imp.Notes...)
	list := widget.NewList(
		func() int { return len(notes) + len(imp.Points) },
		func() fyne.CanvasObject {
			label := widget.NewLabel("")
			label.Truncation = fyne.TextTruncateEllipsis
			return label
		},
		func(id widget.ListItemID, obj fyne.CanvasObject) {
			label := obj.(*widget.Label)
			label.Importance = widget.MediumImportance
			if id < len(notes) {
				label.Importance = widget.WarningImportance
				label.SetText(notes[id])
				return
			}
			i := id - len(notes)
			p := imp.Points[i]
			order := ""
			if p.Type != typeString && p.Regs() > 1 {
				order = fmt.Sprintf(" · 字节序 %v", p.Order)
				if imp.NoOrder {
					order += "（默认）"
				}
			}
			row := ""
			if i < len(imp.SourceRows) {
				row = fmt.Sprintf("第 %d 行 · ", imp.SourceRows[i])
			}
			label.SetText(fmt.Sprintf("%s%s · %s · %v · 占 %d 个地址%s", row, p.Ref(), p.Name, p.Type, p.Regs(), order))
		},
	)
	detail := widget.NewLabel("选中一行查看点名称或校验提示。")
	detail.Wrapping = fyne.TextWrapWord
	list.OnSelected = func(id widget.ListItemID) {
		if id < len(notes) {
			detail.SetText(notes[id])
			return
		}
		p := imp.Points[id-len(notes)]
		detail.SetText(strings.TrimSpace(p.Name + " " + p.Unit))
	}
	return container.NewBorder(summary, detail, nil, nil, list)
}
