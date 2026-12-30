package ui

import (
	"errors"
	"strconv"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/widget"
	"modbus-ai-studio/internal/control"
	"modbus-ai-studio/internal/modbus"
)

type verificationPicker struct {
	mode, fc         *widget.Select
	offset, expected *widget.Entry
	content          fyne.CanvasObject
}

func newVerificationPicker(change func()) *verificationPicker {
	p := &verificationPicker{
		mode:   widget.NewSelect([]string{"原地址回读", "仅写入（不读原值，不回读）", "指定反馈点（同站）"}, nil),
		fc:     widget.NewSelect([]string{"01 线圈", "02 离散输入", "03 保持寄存器", "04 输入寄存器"}, nil),
		offset: widget.NewEntry(), expected: widget.NewEntry(),
	}
	p.mode.SetSelectedIndex(0)
	p.fc.SetSelectedIndex(2)
	p.offset.SetPlaceHolder("反馈偏移")
	p.expected.SetPlaceHolder("期望原始值")
	row := container.NewGridWithColumns(3, p.fc, p.offset, p.expected)
	row.Hide()
	p.content = container.NewVBox(p.mode, row)
	changed := func(string) {
		if change != nil {
			change()
		}
	}
	p.mode.OnChanged = func(s string) {
		if p.mode.SelectedIndex() == 2 {
			row.Show()
		} else {
			row.Hide()
		}
		changed(s)
	}
	p.fc.OnChanged = changed
	p.offset.OnChanged = changed
	p.expected.OnChanged = changed
	return p
}
func (p *verificationPicker) value(t control.Target) (control.Verification, error) {
	var v control.Verification
	switch p.mode.SelectedIndex() {
	case 0:
	case 1:
		v.Mode = control.WriteOnly
	case 2:
		off, e1 := strconv.ParseUint(strings.TrimSpace(p.offset.Text), 10, 16)
		val, e2 := strconv.ParseUint(strings.TrimSpace(p.expected.Text), 10, 16)
		if e1 != nil || e2 != nil {
			return v, errors.New("请填写反馈偏移和期望原始值，范围 0–65535")
		}
		v = control.Verification{Mode: control.Feedback, Function: modbus.FunctionCode(p.fc.SelectedIndex() + 1), Address: uint16(off), Expected: uint16(val)}
	default:
		return v, errors.New("请选择验证方式")
	}
	return v, v.Validate(t)
}
