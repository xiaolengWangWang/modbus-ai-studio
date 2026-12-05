package ui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"

	"modbus-ai-studio/internal/configgen"
	"modbus-ai-studio/internal/modbus"
)

func (ws *Workspace) configReadSpec(w *readWindow) (configgen.ReadSpec,error) {
	cfg,err:=ws.connConfig()
	if err!=nil {return configgen.ReadSpec{},err}
	if cfg.mode!=modbus.ModeTCP || cfg.useSim {return configgen.ReadSpec{},errors.New("首批仅支持非模拟器的 Modbus TCP 配置导出")}
	d:=w.def
	s:=configgen.ReadSpec{Target:cfg.target,Slave:d.Slave,Function:d.Function,Start:d.Start,Quantity:d.Qty,Interval:d.Scan,Timeout:cfg.timeout}
	for i:=0;i<d.Qty; {
		f:=w.valueFormat(i)
		if f.start!=i||f.width<1||i+f.width>d.Qty||f.kind==kindASCII {return s,fmt.Errorf("%s 的数据类型或完整性不支持导出",modbus.Reference(d.area(),d.Start+uint16(i)))}
		p:=point{Area:d.area(),Offset:d.Start+uint16(i),Type:f.kind.dataType(),Order:f.order.For(f.kind.dataType()),Scale:1}
		if d.bits(){p.Type,p.Order=modbus.TypeBool,modbus.OrderAB}
		if f.kind==kindPoint {
			if found,ok:=ws.points.Get(p.Area,p.Offset);ok {p=found
			} else if bits:=w.bitPoints(p.Offset);len(bits)>0 {
				s.Points=append(s.Points,bits...);i+=f.width;continue
			} else if !d.bits(){p.Type,p.Order=modbus.TypeUint16,modbus.OrderAB}
		}
		s.Points=append(s.Points,p)
		i+=f.width
	}
	return s,nil
}

func (ws *Workspace) showConfigGenerator(w *readWindow) {
	spec,err:=ws.configReadSpec(w)
	if err!=nil {dialog.ShowError(err,ws.win);return}
	preview:=widget.NewMultiLineEntry()
	preview.TextStyle.Monospace=true
	preview.Wrapping=fyne.TextWrapBreak
	preview.Disable()
	status:=widget.NewLabel("")
	status.Wrapping=fyne.TextWrapWord
	var data []byte
	var ext string
	copyBtn,saveBtn:=widget.NewButton("复制配置",nil),widget.NewButton("保存配置",nil)
	mode:=widget.NewSelect([]string{"Telegraf v1.33 TOML","Node-RED v5 JSON"},nil)
	build:=func(choice string){
		var err error
		data=nil
		copyBtn.Disable();saveBtn.Disable()
		if strings.HasPrefix(choice,"Telegraf"){ext="toml";data,err=configgen.Telegraf(spec)}else{ext="json";data,err=configgen.NodeRED(spec)}
		if err!=nil {preview.SetText("");status.SetText(err.Error());return}
		preview.SetText(string(data))
		status.SetText("本地生成，只读配置草稿。不会自动执行、部署或发送设备请求；Node-RED 默认禁用，输出原始数组。")
		copyBtn.Enable();saveBtn.Enable()
	}
	mode.OnChanged=build
	copyBtn.OnTapped=func(){if len(data)>0 {ws.app.Clipboard().SetContent(string(data))}}
	saveBtn.OnTapped=func(){
		if len(data)==0{return}
		frozen:=append([]byte(nil),data...)
		d:=dialog.NewFileSave(func(wc fyne.URIWriteCloser,err error){
			if err!=nil {if wc!=nil{wc.Close()};dialog.ShowError(err,ws.win);return}
			if wc==nil{return}
			ws.fileTask(ws.win,"保存配置","正在保存只读配置…",func(ctx context.Context)(func(),error){return nil,writeAll(ctx,wc,frozen)})
		},ws.win)
		d.SetFileName("modbus-config-v2.7.0-"+time.Now().Format("20060102-150405")+"."+ext)
		d.Show()
	}
	mode.SetSelected("Telegraf v1.33 TOML")
	body:=container.NewBorder(container.NewVBox(mode,status),container.NewHBox(copyBtn,saveBtn),nil,nil,preview)
	d:=dialog.NewCustom("只读采集配置生成","关闭",body,ws.win)
	d.Resize(fyne.NewSize(780,560));d.Show()
}
