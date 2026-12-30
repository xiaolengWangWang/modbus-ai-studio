package ui

import (
	"fyne.io/fyne/v2/test"
	"modbus-ai-studio/internal/control"
	"modbus-ai-studio/internal/modbus"
	"testing"
)

func TestWriteVerificationPicker(t *testing.T) {
	test.NewTempApp(t)
	p := newVerificationPicker(nil)
	target := control.Target{Address: 5, Type: modbus.TypeUint16}
	if v, err := p.value(target); err != nil || v.Mode != control.Original {
		t.Fatal(v, err)
	}
	p.mode.SetSelectedIndex(2)
	if _, err := p.value(target); err == nil {
		t.Fatal("empty feedback accepted")
	}
	p.offset.SetText("5")
	p.expected.SetText("1")
	if _, err := p.value(target); err == nil {
		t.Fatal("self feedback accepted")
	}
	p.fc.SetSelectedIndex(1)
	if v, err := p.value(target); err != nil || v.Function != 2 || v.Address != 5 || v.Expected != 1 {
		t.Fatal(v, err)
	}
	p.expected.SetText("65536")
	if _, err := p.value(target); err == nil {
		t.Fatal("overflow")
	}
	p.mode.SetSelectedIndex(1)
	if v, err := p.value(target); err != nil || v.Mode != control.WriteOnly || v.Function != 0 {
		t.Fatal(v, err)
	}
}
