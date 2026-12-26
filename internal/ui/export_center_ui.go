package ui

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"

	ecosystem "modbus-ai-studio/internal/export"
	"modbus-ai-studio/internal/modbus"
)

func (ws *Workspace) showExportCenter() {
	ws.exportCenter(func(name string, data []byte) { ws.saveDiagnosticFileTo(ws.win, name, data) }).Show()
}

// Render large flow previews by visible line. Saving and copying use the same bytes.
func exportLines(lines *[]string) *widget.List {
	return widget.NewList(func() int { return len(*lines) }, func() fyne.CanvasObject {
		l := widget.NewLabel("")
		l.TextStyle = fyne.TextStyle{Monospace: true}

		return l
	}, func(i widget.ListItemID, o fyne.CanvasObject) {
		o.(*widget.Label).SetText(strings.TrimSuffix((*lines)[i], "\r"))
	})
}

func (ws *Workspace) exportCenter(save func(string, []byte)) dialog.Dialog {
	pts := ws.points.List()
	platforms := []ecosystem.TargetPlatform{ecosystem.Telegraf, ecosystem.ViSCADA, ecosystem.NodeRED}
	target := widget.NewSelect([]string{"Telegraf TOML", "viSCADA CSV", "Node-RED Flow JSON"}, nil)
	target.SetSelectedIndex(0)
	entry := func(s string) *widget.Entry { e := widget.NewEntry(); e.SetText(s); return e }
	device := entry("modbus_device")
	slave := entry("1")
	if w := ws.current(); w != nil {
		if w.def.Name != "" {
			device.SetText(w.def.Name)
		}
		if w.def.Slave != 0 {
			slave.SetText(strconv.Itoa(int(w.def.Slave)))
		}
	}
	poll := entry("10s")
	mode := widget.NewSelect([]string{"TCP", "RTU"}, nil)
	address := entry(ws.networkTarget())
	baud := entry(ws.baud.Text)
	frame := entry(ws.frameFmt.Selected)
	switch protoModes[ws.proto.Selected] {
	case modbus.ModeTCP:
		mode.SetSelected("TCP")
	case modbus.ModeRTU:
		mode.SetSelected("RTU")
		address.SetText(ws.port.Selected)
	default:
		mode.PlaceHolder = "请选择协议"
	}
	var lines, issues []string
	preview, checks := exportLines(&lines), exportLines(&issues)
	tabs := container.NewAppTabs(container.NewTabItem("配置预览", preview), container.NewTabItem("导出预检", checks))
	summary := widget.NewLabel("")
	summary.Wrapping = fyne.TextWrapWord
	var data, mapping []byte
	var file string
	copyBtn := widget.NewButton("复制内容", func() { ws.win.Clipboard().SetContent(string(data)) })
	saveBtn := widget.NewButton("保存配置文件", func() { save(file, data) })
	mapBtn := widget.NewButton("保存字段映射", func() {
		if len(mapping) > 0 {
			save(strings.SplitN(file, ".", 2)[0]+"-mapping.csv", mapping)
		}
	})
	refresh := func() {
		idx := target.SelectedIndex()
		if idx < 0 {
			return
		}
		platform := platforms[idx]
		csv := platform == ecosystem.ViSCADA
		serial := mode.Selected == "RTU"
		for _, e := range []*widget.Entry{slave, poll, address, device} {
			if csv {
				e.Disable()
			} else {
				e.Enable()
			}
		}
		if csv {
			mode.Disable()
		} else {
			mode.Enable()
		}
		for _, e := range []*widget.Entry{frame, baud} {
			if serial && !csv {
				e.Enable()
			} else {
				e.Disable()
			}
		}
		id, idErr := strconv.ParseUint(strings.TrimSpace(slave.Text), 10, 8)
		rate, rateErr := strconv.Atoi(strings.TrimSpace(baud.Text))
		p := ecosystem.ExportProfile{DeviceName: strings.TrimSpace(device.Text), Mode: strings.ToLower(mode.Selected), Address: strings.TrimSpace(address.Text), BaudRate: rate, FrameFormat: strings.ToUpper(strings.TrimSpace(frame.Text)), SlaveID: byte(id), PollInterval: strings.TrimSpace(poll.Text)}
		var r ecosystem.Result
		if !csv && mode.Selected == "" {
			r.Issues = ecosystem.Preflight(pts, platform)
			r.Issues = append(r.Issues, ecosystem.Diagnostic{Severity: "ERROR", Message: ws.proto.Selected + " 暂不支持直接导出，请明确选择 TCP 或 RTU 并核对目标地址。"})
		} else {
			r = ecosystem.Generate(pts, platform, p)
		}
		if !csv && (idErr != nil || id == 0 || id > 247) {
			r.Issues = append(r.Issues, ecosystem.Diagnostic{Severity: "ERROR", Message: "站号应为 1–247"})
		}
		if !csv && serial && (rateErr != nil || rate <= 0 || p.FrameFormat == "") {
			r.Issues = append(r.Issues, ecosystem.Diagnostic{Severity: "ERROR", Message: "请填写波特率和帧格式"})
		}
		issues = nil
		warnings, errors := 0, 0
		for _, d := range r.Issues {
			if d.Severity == "ERROR" {
				errors++
			} else {
				warnings++
			}
			issues = append(issues, d.Severity+" · "+d.Message)
		}
		if len(issues) == 0 {
			issues = []string{"未发现配置问题。"}
		}
		mapping = r.MappingCSV()
		if len(mapping) == 0 {
			mapBtn.Disable()
		} else {
			mapBtn.Enable()
		}
		data = r.Data
		if r.Blocked() {
			data = nil
			copyBtn.Disable()
			saveBtn.Disable()
			lines = []string{"请先修正导出预检中的错误。"}
			if !csv && mode.Selected == "" {
				lines = append(lines, ws.proto.Selected+" 暂不支持直接导出，请明确选择 TCP 或 RTU。")
			}
		} else {
			copyBtn.Enable()
			saveBtn.Enable()
			lines = strings.Split(strings.TrimPrefix(string(data), "\uFEFF"), "\n")
		}
		file = fmt.Sprintf("modbus-%s-%s.%s", platform, time.Now().Format("20060102-150405"), []string{"conf", "csv", "json"}[idx])
		hint := []string{"按连续块生成采集配置。", "按 14 列模板导出，地址从 0 开始。", "导入前需安装 node-red-contrib-modbus。"}[idx]
		summary.SetText(fmt.Sprintf("%d 个点 · %d 个连续块 · %d 条预警 · %d 项错误   %s", len(pts), r.Blocks, warnings, errors, hint))
		lines = wrapExportLines(lines)
		issues = wrapExportLines(issues)
		preview.Refresh()
		checks.Refresh()
		preview.ScrollToTop()
		checks.ScrollToTop()
	}
	target.OnChanged = func(string) { refresh() }
	mode.OnChanged = func(s string) {
		if s == "RTU" {
			address.SetText(ws.port.Selected)
		} else {
			address.SetText(ws.networkTarget())
		}
		refresh()
	}
	for _, e := range []*widget.Entry{device, slave, poll, address, baud, frame} {
		e.OnChanged = func(string) { refresh() }
	}
	refresh()
	field := func(name string, o fyne.CanvasObject) fyne.CanvasObject {
		return container.NewBorder(nil, nil, widget.NewLabel(name), nil, o)
	}
	header := container.NewVBox(container.NewGridWithColumns(2, field("平台", target), field("设备", device)), container.NewGridWithColumns(3, field("站号", slave), field("周期", poll), field("模式", mode)), container.NewGridWithColumns(3, field("地址", address), field("波特率", baud), field("帧格式", frame)), summary)
	d := dialog.NewCustom("生态配置导出中心", "关闭", container.NewBorder(header, container.NewHBox(mapBtn, copyBtn, saveBtn), nil, nil, tabs), ws.win)
	size := ws.win.Canvas().Size()
	d.Resize(fyne.NewSize(min(970, size.Width*.96), min(630, size.Height*.94)))
	return d
}

func wrapExportLines(lines []string) []string {
	var out []string
	for _, line := range lines {
		line = strings.TrimSuffix(line, "\r")
		width, start := 0, 0
		for i, r := range line {
			if width >= 72 {
				out = append(out, line[start:i])
				start = i
				width = 0
			}
			width++
			if r > 127 {
				width++
			}
		}
		out = append(out, line[start:])
	}
	return out
}
