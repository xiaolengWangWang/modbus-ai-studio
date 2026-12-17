package ui

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"unicode"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"

	"modbus-ai-studio/internal/points"
)

type draftOptions struct {
	first, last int
	prefix      string
	batch       bool
}

func (o draftOptions) validate(d readDef) error {
	if d.Function < 1 || d.Function > 4 || d.Qty <= 0 || o.first < int(d.Start) || o.last >= int(d.Start)+d.Qty || o.first > o.last || o.last > 65535 {
		return fmt.Errorf("请输入本次检测范围内的起止偏移，起点不能大于终点")
	}
	for _, r := range o.prefix {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' && r != '-' {
			return fmt.Errorf("前缀只支持文字、数字、下划线和连字符")
		}
	}
	if strings.HasPrefix(o.prefix, "-") || len([]rune(o.prefix)) > 40 {
		return fmt.Errorf("前缀不能以连字符开头，最多 40 个字符")
	}
	return nil
}

func (draft draftOptions) offsets(d readDef, states []int8) ([]int, int, int) {
	var indexes []int
	single, batch := 0, 0
	for i := draft.first - int(d.Start); i <= draft.last-int(d.Start) && i < len(states); i++ {
		switch states[i] {
		case 1:
			single++
		case 2:
			batch++
			if !draft.batch {
				continue
			}
		default:
			continue
		}
		indexes = append(indexes, i)
	}
	return indexes, single, batch
}

func draftStatus(s int8) string {
	if s == 1 {
		return "单独读取成功"
	}
	return "批量返回，未逐点验证"
}
func probeDraftCSV(d readDef, states []int8) ([]byte, error) {
	return (draftOptions{first: int(d.Start), last: int(d.Start) + d.Qty - 1}).csv(d, states)
}
func (o draftOptions) csv(d readDef, states []int8) ([]byte, error) {
	if err := o.validate(d); err != nil {
		return nil, err
	}
	indexes, _, _ := o.offsets(d, states)
	if len(indexes) == 0 {
		return nil, fmt.Errorf("当前范围没有可导出的地址")
	}
	samples := make([]points.ProbeRegisterSample, len(indexes))
	for j, i := range indexes {
		samples[j] = points.ProbeRegisterSample{SlaveID: d.Slave, FunctionCode: uint8(d.Function), Offset: d.Start + uint16(i), Readable: true}
	}
	drafts := points.ToPointDrafts(samples, points.ProbeToDraftOptions{UseManualAddress: true, NamePrefix: o.prefix})
	for j, i := range indexes {
		drafts[j].Access = "RO"
		drafts[j].Note = fmt.Sprintf("FC%02d · 偏移 %d · %s；请核对类型、字节序与单位", d.Function, int(d.Start)+i, draftStatus(states[i]))
	}
	return points.FormatStandardTemplateCSV(drafts)
}

func (ws *Workspace) exportProbeDraft(d readDef, states []int8) {
	first, last, prefix := widget.NewEntry(), widget.NewEntry(), widget.NewEntry()
	first.SetText(strconv.Itoa(int(d.Start)))
	last.SetText(strconv.Itoa(int(d.Start) + d.Qty - 1))
	prefix.SetPlaceHolder("默认按数据区命名")
	batch := widget.NewCheck("包含批量返回、未逐点验证的地址", nil)
	hint := widget.NewLabel("")
	hint.Wrapping = fyne.TextWrapWord
	var indexes []int
	var opts draftOptions
	list := widget.NewList(func() int { return len(indexes) }, func() fyne.CanvasObject {
		l := widget.NewLabel("")
		l.Truncation = fyne.TextTruncateEllipsis
		return l
	}, func(n widget.ListItemID, obj fyne.CanvasObject) {
		if n < 0 || n >= len(indexes) {
			return
		}
		i := indexes[n]
		off := d.Start + uint16(i)
		name, addr := points.ProbeDraftIdentity(points.ProbeRegisterSample{FunctionCode: uint8(d.Function), Offset: off}, points.ProbeToDraftOptions{UseManualAddress: true, NamePrefix: opts.prefix})
		l := obj.(*widget.Label)
		l.Importance = widget.MediumImportance
		if states[i] == 2 {
			l.Importance = widget.WarningImportance
		}
		l.SetText(fmt.Sprintf("%s   ·   %s   ·   %s", addr, name, draftStatus(states[i])))
	})
	var dlg *dialog.CustomDialog
	generate := func(preview bool) {
		if preview && (ws.importPreview || ws.importTask != nil) {
			dialog.ShowInformation("点表草稿", "请先完成当前点表导入。", ws.win)
			return
		}
		chosen := opts
		dlg.Hide()
		name := fmt.Sprintf("点表草稿-站号%d-FC%02d-%d至%d.csv", d.Slave, d.Function, chosen.first, chosen.last)
		ws.fileTask(ws.win, "生成点表草稿", "正在转换检测结果", func(ctx context.Context) (func(), error) {
			data, err := chosen.csv(d, states)
			if err != nil {
				return nil, err
			}
			if !preview {
				return func() { ws.saveDiagnosticFile(name, data) }, nil
			}
			imp, meta, parseErr := points.ParseCSVPreview(ctx, data, points.CSVDecodeOptions{}, nil)
			return func() {
				if ws.importPreview || ws.importTask != nil {
					dialog.ShowInformation("点表草稿", "已有其他点表正在导入，请稍后重试。", ws.win)
					return
				}
				ws.csvPreview(name, data, imp, meta, parseErr)
			}, nil
		})
	}
	save := widget.NewButton("导出只读 CSV", func() { generate(false) })
	preview := widget.NewButton("转到导入预览", func() { generate(true) })
	update := func() {
		a, e1 := strconv.Atoi(strings.TrimSpace(first.Text))
		b, e2 := strconv.Atoi(strings.TrimSpace(last.Text))
		opts = draftOptions{a, b, strings.TrimSpace(prefix.Text), batch.Checked}
		indexes = nil
		save.Disable()
		preview.Disable()
		if e1 != nil || e2 != nil {
			hint.SetText("起止偏移必须是整数")
		} else if err := opts.validate(d); err != nil {
			hint.SetText(err.Error())
		} else {
			var single, group int
			indexes, single, group = opts.offsets(d, states)
			hint.SetText(fmt.Sprintf("单独读通 %d · 批量返回 %d · 失败或未测 %d · 将导出 %d 个只读点", single, group, b-a+1-single-group, len(indexes)))
			if len(indexes) > 0 {
				save.Enable()
				preview.Enable()
			}
		}
		list.Refresh()
	}
	for _, entry := range []*widget.Entry{first, last, prefix} {
		entry.OnChanged = func(string) { update() }
	}
	batch.OnChanged = func(bool) { update() }
	update()
	top := container.NewVBox(widget.NewLabel(fmt.Sprintf("站号 %d · FC%02d · 协议偏移 %d–%d（从 0 开始）", d.Slave, d.Function, d.Start, int(d.Start)+d.Qty-1)), container.NewGridWithColumns(3, widget.NewLabel("起始偏移"), widget.NewLabel("结束偏移"), widget.NewLabel("点名前缀"), first, last, prefix), batch, hint)
	note := widget.NewLabel("每个地址生成一个只读点。应用点表会替换原点表，站号保持不变。请先核对站号、类型和字节序。")
	note.Wrapping = fyne.TextWrapWord
	dlg = dialog.NewCustom("点表草稿预览", "取消", container.NewBorder(top, note, nil, nil, list), ws.win)
	dlg.SetButtons([]fyne.CanvasObject{widget.NewButton("取消", dlg.Hide), preview, save})
	dlg.Resize(fyne.NewSize(600, 440))
	dlg.Show()
}
