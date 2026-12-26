package ui

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"

	"modbus-ai-studio/internal/diag"
	"modbus-ai-studio/internal/workbench"
)

func (ws *Workspace) configureSmartPoll() {
	w := ws.current()
	if w == nil || (!w.smartPoll && (w.def.bits() || w.def.Qty < 2)) {
		dialog.ShowInformation("智能轮询", "请选择含多个寄存器的读取窗口。", ws.win)
		return
	}
	enable := !w.smartPoll
	action := "开启"
	if !enable {
		action = "关闭"
	}
	dialog.ShowConfirm("智能轮询", action+"当前窗口的智能轮询？仅在读取收到非法地址 02 时尝试按点位分段，两段读数可能有时间差。此选项不会写入工作区。", func(ok bool) {
		if !ok || ws.closed || !slices.Contains(ws.windows, w) {
			return
		}
		if enable && (w.def.bits() || w.def.Qty < 2) {
			return
		}
		if w.smartPoll == enable {
			return
		}
		w.halt()
		w.smartPoll = enable
		w.start()
	}, ws.win)
}

func (ws *Workspace) openFieldProject() {
	p := workbench.Project{Name: "现场项目"}
	name := widget.NewEntry()
	name.SetText(p.Name)
	state := widget.NewLabel("")
	state.Truncation = fyne.TextTruncateEllipsis
	var rows []diag.SnapshotDiffRow
	all := widget.NewCheck("含未变化", nil)
	list := widget.NewList(func() int { return len(rows) }, func() fyne.CanvasObject {
		l := widget.NewLabel("")
		l.Truncation = fyne.TextTruncateEllipsis
		return l
	}, func(i widget.ListItemID, obj fyne.CanvasObject) {
		r := rows[i]
		obj.(*widget.Label).SetText(fmt.Sprintf("%s / %d   %s", r.Key.Area, r.Key.Offset, formatSnapshotDiffRow(r, false)))
	})
	gateway, station, alias, model, note := widget.NewEntry(), widget.NewEntry(), widget.NewEntry(), widget.NewEntry(), widget.NewEntry()
	gateway.SetPlaceHolder("网关名")
	station.SetPlaceHolder("站号")
	alias.SetPlaceHolder("设备名")
	model.SetPlaceHolder("型号")
	note.SetPlaceHolder("备注")
	devices := widget.NewList(func() int { return len(p.Devices) }, func() fyne.CanvasObject {
		l := widget.NewLabel("")
		l.Truncation = fyne.TextTruncateEllipsis
		return l
	}, func(i widget.ListItemID, obj fyne.CanvasObject) {
		d := p.Devices[i]
		obj.(*widget.Label).SetText(fmt.Sprintf("%s → %d   %s   %s   %s   %s", d.Gateway, d.Slave, d.Alias, d.Model, d.Note, d.Evidence))
	})
	devices.OnSelected = func(i widget.ListItemID) {
		d := p.Devices[i]
		gateway.SetText(d.Gateway)
		station.SetText(strconv.Itoa(d.Slave))
		alias.SetText(d.Alias)
		model.SetText(d.Model)
		note.SetText(d.Note)
	}
	refresh := func() {
		devices.UnselectAll()
		p.Sort()
		devices.Refresh()
		rows = nil
		status := fmt.Sprintf("基准 %d 字节 · 对比 %d 字节 · %d 台设备", len(p.Left), len(p.Right), len(p.Devices))
		if p.Left != "" && p.Right != "" {
			var err error
			rows, err = p.Compare(all.Checked)
			if err != nil {
				dialog.ShowError(err, ws.win)
			}
			status += fmt.Sprintf(" · 比较结果 %d 行", len(rows))
		}
		state.SetText(status)
		list.Refresh()
	}
	closed := false
	rev := 0
	all.OnChanged = func(bool) { refresh() }
	read := func(title string, limit int64, apply func(string) error) {
		curRev := rev
		showFileOpen(ws.win, title, []string{".json"}, func(f fyne.URIReadCloser, err error) {
			if err == nil && f == nil {
				return
			}
			if closed || ws.closed || curRev != rev {
				if f != nil {
					_ = f.Close()
				}
				return
			}
			if err == nil {
				defer f.Close()
				var raw string
				raw, err = workbench.Read(f, limit)
				if err == nil {
					err = apply(raw)
				}
			}
			if err != nil {
				dialog.ShowError(err, ws.win)
				return
			}
			refresh()
		})
	}
	open := widget.NewButton("打开项目", func() {
		read("打开项目", workbench.MaxProject, func(raw string) error {
			next, err := workbench.Open(raw)
			if err == nil {
				rev++
				p = next
				name.SetText(p.Name)
				for _, e := range []*widget.Entry{gateway, station, alias, model, note} {
					e.SetText("")
				}
			}
			return err
		})
	})
	save := widget.NewButton("另存项目", func() {
		p.Name = strings.TrimSpace(name.Text)
		data, err := p.Encode()
		if err != nil {
			dialog.ShowError(err, ws.win)
			return
		}
		ws.saveDiagnosticFile("project.json", data)
	})
	load := func(label string, target *string) *widget.Button {
		return widget.NewButton(label, func() {
			read(label, workbench.MaxSnapshot, func(raw string) error {
				if _, err := workbench.Parse(raw); err != nil {
					return err
				}
				*target = raw
				return nil
			})
		})
	}
	capture := widget.NewButton("保存当前窗口快照", func() {
		samples, _ := ws.checklistSamples(false)
		if len(samples) == 0 {
			dialog.ShowError(errors.New("当前窗口没有可保存的点位"), ws.win)
			return
		}
		data, err := json.Marshal(workbench.Capture("desktop", samples))
		if err == nil {
			_, err = workbench.Parse(string(data))
		}
		if err != nil {
			dialog.ShowError(err, ws.win)
			return
		}
		ws.saveDiagnosticFile("snapshot.json", data)
	})
	csv := widget.NewButton("导出差分", func() {
		if p.Left == "" || p.Right == "" {
			dialog.ShowInformation("差分", "请先打开两份快照。", ws.win)
			return
		}
		b, err := diag.FormatSnapshotDiffCSV(rows, false)
		if err != nil {
			dialog.ShowError(err, ws.win)
			return
		}
		ws.saveDiagnosticFile("diff.csv", b)
	})
	importHits := widget.NewButton("导入搜索结果", func() {
		read("导入已完成的站号搜索 JSON", workbench.MaxSnapshot, func(raw string) error {
			return p.ImportScan(gateway.Text, raw)
		})
	})
	upsert := widget.NewButton("保存到项目", func() {
		id, _ := strconv.Atoi(strings.TrimSpace(station.Text))
		if err := p.Upsert(workbench.Device{Gateway: gateway.Text, Slave: id, Alias: alias.Text, Model: model.Text, Note: note.Text}, false); err != nil {
			dialog.ShowError(err, ws.win)
			return
		}
		refresh()
	})
	header := container.NewVBox(container.NewBorder(nil, nil, open, save, name), state)
	snap := container.NewHBox(load("打开基准", &p.Left), load("打开对比", &p.Right), capture, all, csv)
	editor := container.NewVBox(container.NewGridWithColumns(3, gateway, station, importHits), container.NewGridWithColumns(4, alias, model, note, upsert))
	tabs := container.NewAppTabs(
		container.NewTabItem("离线差分", container.NewBorder(snap, nil, nil, nil, list)),
		container.NewTabItem("网关与设备档案", container.NewBorder(editor, nil, nil, nil, devices)))
	refresh()
	footer := widget.NewLabel("项目包含原始快照。打开其他项目或关闭前，请先另存修改。")
	d := dialog.NewCustom("项目工作台", "关闭", container.NewBorder(header, footer, nil, nil, tabs), ws.win)
	d.SetOnClosed(func() { closed = true })
	size := ws.win.Canvas().Size()
	d.Resize(fyne.NewSize(min(960, size.Width*.96), min(650, size.Height*.94)))
	d.Show()
}
