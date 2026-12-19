package ui

import (
	"fmt"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"

	"modbus-ai-studio/internal/points"
)

const (
	importStrategyOptReplace   = "替换当前点表（默认）"
	importStrategyOptAppend    = "追加合并到当前点表"
	importStrategyOptNewWindow = "在新窗口中导入"
)

type importStrategyBar struct {
	root          fyne.CanvasObject
	sel           *widget.Select
	hint          *widget.Label
	existingCount int
}

func newImportStrategyBar(existingCount int) *importStrategyBar {
	b := &importStrategyBar{existingCount: existingCount}
	b.hint = widget.NewLabel("")
	b.hint.Wrapping = fyne.TextWrapWord
	b.sel = widget.NewSelect([]string{
		importStrategyOptReplace,
		importStrategyOptAppend,
		importStrategyOptNewWindow,
	}, func(string) {
		b.updateHint()
	})
	b.sel.SetSelected(importStrategyOptReplace)
	b.updateHint()
	b.root = container.NewVBox(
		container.NewHBox(widget.NewLabel("导入策略"), b.sel),
		b.hint,
		widget.NewSeparator(),
	)
	return b
}

func (b *importStrategyBar) strategy() points.ImportStrategy {
	switch b.sel.Selected {
	case importStrategyOptAppend:
		return points.ImportStrategyAppend
	case importStrategyOptNewWindow:
		return points.ImportStrategyNewWindow
	default:
		return points.ImportStrategyReplace
	}
}

func (b *importStrategyBar) updateHint() {
	switch b.strategy() {
	case points.ImportStrategyAppend:
		if b.existingCount > 0 {
			b.hint.SetText(fmt.Sprintf("当前工作区已有 %d 个点；追加合并将保留原有点位，同地址点位以新点表为准。", b.existingCount))
		} else {
			b.hint.SetText("当前工作区暂无点表；将直接导入新点表并按范围自动补建读取窗口。")
		}
	case points.ImportStrategyNewWindow:
		b.hint.SetText("将新建独立主窗口（沿用当前连接参数）并导入点表，当前工作区点表与读取窗口保持不变。")
	default:
		if b.existingCount > 0 {
			b.hint.SetText(fmt.Sprintf("当前工作区已有 %d 个点；替换将用新点表覆盖原有点表，已有读取窗口的站号保持不变。", b.existingCount))
		} else {
			b.hint.SetText("用新点表初始化当前工作区，并按范围自动补建读取窗口。")
		}
	}
}

func (ws *Workspace) showPointImportPreview(name string, imp pointImport) {
	ws.importPreview = true
	bar := newImportStrategyBar(len(ws.points))
	content := container.NewBorder(bar.root, nil, nil, nil, pointPreview(name, imp))
	d := dialog.NewCustomConfirm("点表导入预检", "应用点表", "取消", content, func(apply bool) {
		if apply && !ws.closed {
			target, msg := ws.applyImportWithStrategy(imp, bar.strategy())
			if target != nil {
				target.showImportResult(msg)
			}
		}
	}, ws.win)
	d.SetOnClosed(func() { ws.importPreview = false })
	d.Resize(fyne.NewSize(680, 440))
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
