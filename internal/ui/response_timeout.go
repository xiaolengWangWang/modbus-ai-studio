package ui

import (
	"strconv"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"
)

func (ws *Workspace) showResponseTimeout() {
	if ws.connecting {
		return
	}
	value := widget.NewEntry()
	value.SetText(strconv.FormatInt(ws.timeout.Milliseconds(), 10))
	value.Validator = func(s string) error {
		_, err := parseTimeout(s)
		return err
	}
	hint := widget.NewLabel("适用于 Modbus 请求的响应等待，调整后从下一次请求开始生效。TCP 建连超时单独计算。")
	hint.Wrapping = fyne.TextWrapWord
	form := dialog.NewForm("响应超时", "应用", "取消", []*widget.FormItem{
		widget.NewFormItem("响应超时（ms）", value),
		widget.NewFormItem("", hint),
	}, func(ok bool) {
		if !ok || ws.closed || ws.connecting {
			return
		}
		if t, err := parseTimeout(value.Text); err == nil {
			ws.setTimeout(t)
			ws.saveConnPrefs()
		}
	}, ws.win)
	form.Resize(fyne.NewSize(420, 0))
	form.Show()
}
