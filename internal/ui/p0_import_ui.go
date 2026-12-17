package ui

import (
	"fmt"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/widget"

	"modbus-ai-studio/internal/points"
)

const (
	p0EncodingOptAuto    = "自动识别"
	p0EncodingOptUTF8    = "UTF-8"
	p0EncodingOptGB18030 = "GB18030 / GBK"

	p0SepOptAuto  = "自动识别"
	p0SepOptComma = "逗号 (,)"
	p0SepOptSemi  = "分号 (;)"
	p0SepOptTab   = "制表符 (Tab)"

	p0FilterAll     = "全部"
	p0FilterError   = "仅错误"
	p0FilterWarning = "仅预警"
)

// P0ImportDiagnosticPanel provides self-contained UI controls for P0 point-table import:
// CSV encoding/delimiter override, line-level error & register-overlap diagnostics filtering,
// and UTF-8 BOM error report CSV export.
type P0ImportDiagnosticPanel struct {
	root       fyne.CanvasObject
	encSelect  *widget.Select
	sepSelect  *widget.Select
	filterSel  *widget.Select
	metaLbl    *widget.Label
	summaryLbl *widget.Label
	exportBtn  *widget.Button
	list       *widget.List

	allDiags      []points.ImportRowDiagnostic
	filteredDiags []points.ImportRowDiagnostic
	syncing       bool

	onOptionsChanged func(points.CSVDecodeOptions)
	onExportCSV      func([]byte)
}

// NewP0ImportDiagnosticPanel constructs a reusable P0 import diagnostic panel.
func NewP0ImportDiagnosticPanel(onOptionsChanged func(points.CSVDecodeOptions), onExportCSV func([]byte)) *P0ImportDiagnosticPanel {
	p := &P0ImportDiagnosticPanel{
		onOptionsChanged: onOptionsChanged,
		onExportCSV:      onExportCSV,
	}

	p.encSelect = widget.NewSelect([]string{
		p0EncodingOptAuto,
		p0EncodingOptUTF8,
		p0EncodingOptGB18030,
	}, func(string) {
		if p.syncing {
			return
		}
		if p.onOptionsChanged != nil {
			p.onOptionsChanged(p.DecodeOptions())
		}
	})

	p.sepSelect = widget.NewSelect([]string{
		p0SepOptAuto,
		p0SepOptComma,
		p0SepOptSemi,
		p0SepOptTab,
	}, func(string) {
		if p.syncing {
			return
		}
		if p.onOptionsChanged != nil {
			p.onOptionsChanged(p.DecodeOptions())
		}
	})

	p.filterSel = widget.NewSelect([]string{
		p0FilterAll,
		p0FilterError,
		p0FilterWarning,
	}, func(string) {
		if p.syncing {
			return
		}
		p.applyFilter()
	})

	p.syncing = true
	p.encSelect.SetSelected(p0EncodingOptAuto)
	p.sepSelect.SetSelected(p0SepOptAuto)
	p.filterSel.SetSelected(p0FilterAll)
	p.syncing = false

	p.metaLbl = widget.NewLabel("编码：待解析 · 分隔符：待解析")
	p.metaLbl.Wrapping = fyne.TextWrapWord

	p.summaryLbl = widget.NewLabel("校验通过，无错误或寄存器重叠预警")
	p.summaryLbl.Wrapping = fyne.TextWrapWord

	p.exportBtn = widget.NewButton("导出错误明细 (CSV)", func() {
		data, err := p.ExportDiagnosticsCSV()
		if err != nil || len(data) == 0 {
			return
		}
		if p.onExportCSV != nil {
			p.onExportCSV(data)
		}
	})
	p.exportBtn.Disable()

	p.list = widget.NewList(
		func() int {
			return len(p.filteredDiags)
		},
		func() fyne.CanvasObject {
			lbl := widget.NewLabel("")
			lbl.Wrapping = fyne.TextWrapWord
			return lbl
		},
		func(id widget.ListItemID, obj fyne.CanvasObject) {
			if id < 0 || id >= len(p.filteredDiags) {
				return
			}
			d := p.filteredDiags[id]
			obj.(*widget.Label).SetText(formatP0DiagnosticRow(d))
		},
	)

	topControls := container.NewVBox(
		container.NewHBox(
			widget.NewLabel("文件编码"),
			p.encSelect,
			widget.NewLabel("分隔符"),
			p.sepSelect,
		),
		container.NewHBox(
			widget.NewLabel("筛选"),
			p.filterSel,
			p.exportBtn,
		),
		p.metaLbl,
		p.summaryLbl,
		widget.NewSeparator(),
	)

	p.root = container.NewBorder(topControls, nil, nil, nil, p.list)
	return p
}

// Object returns the root Fyne canvas object for embedding in import preview dialogs.
func (p *P0ImportDiagnosticPanel) Object() fyne.CanvasObject {
	return p.root
}

// DecodeOptions converts the current UI selections into points.CSVDecodeOptions.
func (p *P0ImportDiagnosticPanel) DecodeOptions() points.CSVDecodeOptions {
	opts := points.CSVDecodeOptions{Encoding: "auto"}
	switch p.encSelect.Selected {
	case p0EncodingOptUTF8:
		opts.Encoding = "utf-8"
	case p0EncodingOptGB18030:
		opts.Encoding = "gb18030"
	default:
		opts.Encoding = "auto"
	}

	switch p.sepSelect.Selected {
	case p0SepOptComma:
		opts.Separator = ','
	case p0SepOptSemi:
		opts.Separator = ';'
	case p0SepOptTab:
		opts.Separator = '\t'
	default:
		opts.Separator = 0
	}
	return opts
}

// SetDecodeResult updates the detected encoding/delimiter banner shown in the panel.
func (p *P0ImportDiagnosticPanel) SetDecodeResult(res points.CSVDecodeResult) {
	sepLabel := p0SeparatorDisplay(res.Separator)
	encLabel := res.Encoding
	if encLabel == "" {
		encLabel = "未知"
	}
	if res.HasBOM {
		encLabel += " (BOM)"
	}
	msg := fmt.Sprintf("当前解析：编码 %s · 分隔符 %s", encLabel, sepLabel)
	if res.HasReplacementChar {
		msg += " · 检测到异常替换字符，建议切换编码重试"
	}
	p.metaLbl.SetText(msg)
}

// SetDiagnostics updates the line-level errors and register-overlap warnings displayed in the panel.
func (p *P0ImportDiagnosticPanel) SetDiagnostics(diags []points.ImportRowDiagnostic) {
	p.allDiags = append([]points.ImportRowDiagnostic(nil), diags...)
	p.applyFilter()
}

// FilteredDiagnostics returns the currently visible diagnostics after applying the severity filter.
func (p *P0ImportDiagnosticPanel) FilteredDiagnostics() []points.ImportRowDiagnostic {
	return append([]points.ImportRowDiagnostic(nil), p.filteredDiags...)
}

// ExportDiagnosticsCSV encodes all current diagnostics as a UTF-8 BOM CSV byte slice.
func (p *P0ImportDiagnosticPanel) ExportDiagnosticsCSV() ([]byte, error) {
	if len(p.allDiags) == 0 {
		return nil, nil
	}
	return points.FormatImportDiagnosticsCSV(p.allDiags)
}

func (p *P0ImportDiagnosticPanel) applyFilter() {
	var errCount, warnCount int
	for _, d := range p.allDiags {
		switch d.Severity {
		case points.ImportSeverityError:
			errCount++
		case points.ImportSeverityWarning:
			warnCount++
		}
	}

	filtered := make([]points.ImportRowDiagnostic, 0, len(p.allDiags))
	for _, d := range p.allDiags {
		switch p.filterSel.Selected {
		case p0FilterError:
			if d.Severity != points.ImportSeverityError {
				continue
			}
		case p0FilterWarning:
			if d.Severity != points.ImportSeverityWarning {
				continue
			}
		}
		filtered = append(filtered, d)
	}
	p.filteredDiags = filtered

	if len(p.allDiags) == 0 {
		p.summaryLbl.SetText("校验通过，无错误或寄存器重叠预警")
		p.exportBtn.Disable()
	} else {
		p.summaryLbl.SetText(fmt.Sprintf("共 %d 条问题：错误 %d 条 · 预警 %d 条（当前显示 %d 条）",
			len(p.allDiags), errCount, warnCount, len(p.filteredDiags)))
		p.exportBtn.Enable()
	}
	p.list.Refresh()
}

func p0SeparatorDisplay(sep rune) string {
	switch sep {
	case ',':
		return "逗号 (,)"
	case ';':
		return "分号 (;)"
	case '\t':
		return "制表符 (Tab)"
	default:
		return "自动"
	}
}

func formatP0DiagnosticRow(d points.ImportRowDiagnostic) string {
	level := "预警"
	if d.Severity == points.ImportSeverityError {
		level = "错误"
	}
	target := d.Name
	if d.Address != "" {
		if target != "" {
			target = fmt.Sprintf("%s (%s)", target, d.Address)
		} else {
			target = d.Address
		}
	}
	if target == "" {
		target = "-"
	}
	field := d.Field
	if field == "" {
		field = "-"
	}
	return fmt.Sprintf("第 %d 行 | [%s] | %s | 字段:%s | %s", d.Line, level, target, field, d.Message)
}
