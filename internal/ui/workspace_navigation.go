package ui

import (
	"fmt"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
)

// workspaceNavigation is a secondary command surface, not another device
// connection. All commands use the existing workspace handlers.
type workspaceNavigation struct {
	root *container.Scroll
	connection, safety, polling, responses, failures, latency *widget.Label
}

func (ws *Workspace) buildWorkspaceNavigation() *workspaceNavigation {
	n := &workspaceNavigation{}
	heading := func(text string) *widget.Label {
		return widget.NewLabelWithStyle(text, fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	}
	line := func(text string) *widget.Label {
		l := widget.NewLabel(text)
		l.Truncation = fyne.TextTruncateEllipsis
		return l
	}
	action := func(text string, symbol fyne.Resource, fn func()) *widget.Button {
		b := widget.NewButtonWithIcon(text, symbol, func() {
			if !ws.closed && !ws.dialogOpen() {
				fn()
			}
		})
		b.Alignment = widget.ButtonAlignLeading
		b.Importance = widget.LowImportance
		return b
	}

	n.connection = line("未连接")
	n.safety = line("控制：允许写入")
	n.polling = line("轮询：—")
	n.responses = line("有效响应：—")
	n.failures = line("错误：—")
	n.latency = line("响应耗时：—")

	body := container.NewVBox(
		heading("Modbus AI Studio"),
		line(ws.Version+" · 通信工作台"),
		widget.NewSeparator(),
		heading("工作区"),
		action("打开工作区", theme.FolderOpenIcon(), ws.openWorkspace),
		action("保存工作区", theme.DocumentSaveIcon(), ws.saveWorkspace),
		action("导入点表", theme.FolderOpenIcon(), ws.importPoints),
		widget.NewSeparator(),
		heading("通信诊断"),
		action("通信报文", theme.MailSendIcon(), func() { ws.showWorkspaceDetail(0) }),
		action("运行日志", theme.InfoIcon(), func() { ws.showWorkspaceDetail(1) }),
		action("历史报文", theme.FolderOpenIcon(), ws.openHistory),
		action("自定义请求", theme.MailSendIcon(), ws.openRequestTool),
		action("数据类型调试", theme.SettingsIcon(), func() { ws.openTypeTool(ws.current()) }),
		action("AI 诊断助手", theme.InfoIcon(), ws.inspect.openAI),
		widget.NewSeparator(),
		heading("连接状态"),
		n.connection, n.safety,
		widget.NewSeparator(),
		heading("通信统计"),
		n.polling, n.responses, n.failures, n.latency,
	)
	n.root = container.NewVScroll(body)
	n.root.Hide()
	return n
}

func (ws *Workspace) showWorkspaceDetail(index int) {
	ws.setDetailsShown(true)
	ws.tabs.SelectIndex(index)
}

func navigationLabel(l *widget.Label, text string, importance widget.Importance) {
	if l.Importance == importance && l.Text == text {
		return
	}
	l.Importance = importance
	l.SetText(text)
	l.Refresh()
}

func (n *workspaceNavigation) refresh(ws *Workspace, state string, importance widget.Importance) {
	navigationLabel(n.connection, state, importance)
	if ws.readOnly {
		navigationLabel(n.safety, "控制：只读保护", widget.SuccessImportance)
	} else {
		navigationLabel(n.safety, "控制：允许写入", widget.WarningImportance)
	}
	if ws.session == nil {
		navigationLabel(n.polling, "轮询：—", widget.MediumImportance)
		navigationLabel(n.responses, "有效响应：—", widget.MediumImportance)
		navigationLabel(n.failures, "错误：—", widget.MediumImportance)
		navigationLabel(n.latency, "响应耗时：—", widget.MediumImportance)
		return
	}
	navigationLabel(n.polling, fmt.Sprintf("轮询：%d", ws.stats.polls.Load()), widget.MediumImportance)
	navigationLabel(n.responses, fmt.Sprintf("有效响应：%d", ws.stats.ok.Load()), widget.MediumImportance)
	errs := ws.stats.errs.Load()
	errImportance := widget.MediumImportance
	if errs > 0 {
		errImportance = widget.WarningImportance
	}
	navigationLabel(n.failures, fmt.Sprintf("错误：%d", errs), errImportance)
	rtt := "—"
	if v := ws.stats.rtt.Load(); v > 0 {
		rtt = formatRTT(time.Duration(v))
	}
	navigationLabel(n.latency, "响应耗时："+rtt, widget.MediumImportance)
}
