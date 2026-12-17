package ui

import (
	"context"
	"fmt"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"

	"modbus-ai-studio/internal/points"
)

func (ws *Workspace) saveDiagnosticFile(name string, data []byte) {
	d := dialog.NewFileSave(func(w fyne.URIWriteCloser, err error) {
		if err != nil {
			dialog.ShowError(err, ws.win)
			return
		}
		if w == nil {
			return
		}
		ws.fileTask(ws.win, "导出", "正在保存文件", func(ctx context.Context) (func(), error) { return nil, writeAll(ctx, w, data) })
	}, ws.win)
	d.SetFileName(name)
	d.Show()
}

func csvIssues(imp pointImport, err error) []points.ImportRowDiagnostic {
	var issues []points.ImportRowDiagnostic
	add := func(msg, severity string) {
		var line int
		fmt.Sscanf(msg, "第 %d 行", &line)
		issues = append(issues, points.ImportRowDiagnostic{Line: line, Message: msg, Severity: severity})
	}
	if err != nil {
		add(err.Error(), points.ImportSeverityError)
	}
	for _, msg := range imp.Skipped {
		add(msg, points.ImportSeverityWarning)
	}
	for _, msg := range imp.Notes {
		add(msg, points.ImportSeverityWarning)
	}
	return issues
}

func (ws *Workspace) csvPreview(name string, data []byte, imp pointImport, meta points.CSVDecodeResult, err error) {
	ws.importPreview = true
	ctx, cancel := context.WithCancel(context.Background())
	var stopParse context.CancelFunc
	var d *dialog.CustomDialog
	apply := widget.NewButton("应用点表", func() {
		if ws.closed || len(imp.Points) == 0 {
			return
		}
		d.Hide()
		ws.showImportResult(ws.applyImport(imp))
	})
	apply.Importance = widget.HighImportance
	preview := container.NewStack()
	var update func(pointImport, points.CSVDecodeResult, error)
	var panel *P0ImportDiagnosticPanel
	panel = NewP0ImportDiagnosticPanel(func(opts points.CSVDecodeOptions) {
		if stopParse != nil {
			stopParse()
		}
		parseCtx, stop := context.WithCancel(ctx)
		stopParse = stop
		apply.Disable()
		panel.SetDiagnostics(nil)
		panel.metaLbl.SetText("正在重新解析…")
		panel.summaryLbl.SetText("等待校验结果")
		imp = pointImport{}
		preview.Objects = []fyne.CanvasObject{widget.NewLabel("正在重新解析…")}
		preview.Refresh()
		go func() {
			result, m, e := points.ParseCSVPreview(parseCtx, data, opts, nil)
			uiDo(func() {
				if !ws.closed && parseCtx.Err() == nil {
					update(result, m, e)
				}
			})
		}()
	}, func(b []byte) { ws.saveDiagnosticFile("点表校验.csv", b) })
	tabs := container.NewAppTabs(container.NewTabItem("点位预览", preview), container.NewTabItem("编码与校验", panel.Object()))
	update = func(result pointImport, m points.CSVDecodeResult, e error) {
		imp = result
		panel.SetDecodeResult(m)
		panel.SetDiagnostics(csvIssues(result, e))
		if e != nil {
			apply.Disable()
			imp = pointImport{}
			msg := widget.NewLabel(e.Error())
			msg.Wrapping = fyne.TextWrapWord
			preview.Objects = []fyne.CanvasObject{msg}
			tabs.SelectIndex(1)
		} else {
			preview.Objects = []fyne.CanvasObject{pointPreview(name, result)}
			apply.Enable()
		}
		preview.Refresh()
	}
	update(imp, meta, err)
	d = dialog.NewCustom("点表导入预检", "取消", tabs, ws.win)
	d.SetButtons([]fyne.CanvasObject{widget.NewButton("取消", d.Hide), apply})
	d.SetOnClosed(func() { cancel(); ws.importPreview = false })
	d.Resize(fyne.NewSize(760, 450))
	d.Show()
}

func (ws *Workspace) exportPointTemplate() {
	data, err := points.FormatStandardTemplateCSV(nil)
	if err != nil {
		dialog.ShowError(err, ws.win)
		return
	}
	ws.saveDiagnosticFile("点表模板.csv", data)
}

func probeDraftCSV(d readDef, states []int8) ([]byte, error) {
	var samples []points.ProbeRegisterSample
	for i, state := range states {
		if state != 1 || i >= d.Qty || int(d.Start)+i > 65535 {
			continue
		}
		samples = append(samples, points.ProbeRegisterSample{SlaveID: d.Slave, FunctionCode: uint8(d.Function), Offset: d.Start + uint16(i), Readable: true})
	}
	if len(samples) == 0 {
		return nil, fmt.Errorf("没有读取成功的地址")
	}
	drafts := points.ToPointDrafts(samples, points.ProbeToDraftOptions{UseManualAddress: true})
	// Successful reads provide no evidence of write permissions.
	for i := range drafts {
		drafts[i].Access = "RO"
	}
	return points.FormatStandardTemplateCSV(drafts)
}

func (ws *Workspace) exportProbeDraft(d readDef, states []int8) {
	dialog.ShowConfirm("导出点表草稿", "仅导出本次读取成功的地址，每个地址生成一个只读点。整段返回不代表每个点都已独立验证，请核对站号、数据类型和字节序。", func(ok bool) {
		if !ok {
			return
		}
		ws.fileTask(ws.win, "生成点表草稿", "正在转换检测结果", func(ctx context.Context) (func(), error) {
			data, err := probeDraftCSV(d, states)
			if err != nil {
				return nil, err
			}
			return func() {
				ws.saveDiagnosticFile(fmt.Sprintf("点表草稿-站号%d-FC%02d.csv", d.Slave, d.Function), data)
			}, nil
		})
	}, ws.win)
}
