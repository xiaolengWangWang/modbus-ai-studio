package ui

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"math"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"

	"modbus-ai-studio/internal/modbus"
	"modbus-ai-studio/internal/trend"
)

func (ws *Workspace) trendExportName(at time.Time, format string) string {
	prefix := "trend-v2.7.0-" // Keep the existing filename on other desktop platforms.
	if runtime.GOOS == "windows" {
		prefix = "trend-"
		if v := strings.TrimPrefix(strings.TrimSpace(ws.Version), "v"); v != "" {
			prefix += "v" + v + "-"
		}
	}
	return prefix + at.Format("20060102-150405") + "." + format
}

type trendPoint struct {
	index int
	point point
}

type trendCapture struct {
	points []trendPoint
	buffer *trend.Buffer
}

func (c *trendCapture) record(at time.Time, regs []uint16, err error) {
	values := make([]string, len(c.points))
	if err == nil {
		for i, item := range c.points {
			p, start := item.point, item.index
			end := start+p.Regs()
			if start < 0 || end > len(regs) { continue }
			raw := regs[start:end]
			if exactInt(p.Type, p.Scaling()) && p.Bit == nil {
				values[i], _ = modbus.FormatInt(p.Type, p.Order, raw)
				continue
			}
			v, plausible, err := p.Value(raw)
			if err == nil && plausible && !math.IsNaN(v) && !math.IsInf(v, 0) {
				values[i] = strconv.FormatFloat(v, 'g', -1, 64)
			}
		}
	}
	c.buffer.Add(at, values)
}

func (ws *Workspace) openLiveTrend(w *readWindow) {
	if ws.trendWin != nil { ws.trendWin.Show(); ws.trendWin.RequestFocus(); return }
	if ws.session == nil || w.sel < 0 {
		dialog.ShowInformation("实时趋势", "请连接设备并选中一个或多个连续数值测点（最多 8 个）。", ws.win)
		return
	}
	start, count := w.selectionRange()
	var selected []trendPoint
	var series []trend.Series
	for i := start; i < start+count && i < w.def.Qty; {
		f := w.valueFormat(i)
		if f.start != i || f.width <= 0 || i+f.width > w.def.Qty || f.kind == kindASCII {
			dialog.ShowInformation("实时趋势", "请选择完整的数值测点，不支持文本或不完整的寄存器。", ws.win)
			return
		}
		p := point{Area:w.def.area(), Offset:w.def.Start+uint16(i), Type:f.kind.dataType(), Order:f.order.For(f.kind.dataType()), Scale:1}
		if w.def.bits() {
			p.Type, p.Order = modbus.TypeBool, modbus.OrderAB
		}
		if f.kind == kindPoint {
			if found, ok := ws.points.Get(p.Area, p.Offset); ok {
				p = found
			} else if len(w.bitPoints(p.Offset)) > 0 {
				dialog.ShowInformation("实时趋势", "当前仅支持整值测点，不支持同一寄存器内的多个位点。", ws.win)
				return
			} else {
				p.Type, p.Order = modbus.TypeUint16, modbus.OrderAB
			}
		}
		if p.Type == typeString || p.Regs() != f.width || len(selected) == trend.MaxSeries || (len(series)>0 && p.Unit != series[0].Unit) {
			dialog.ShowInformation("实时趋势", "请选择最多 8 个相同单位的数值测点；不支持字符串或混合单位。", ws.win)
			return
		}
		selected = append(selected, trendPoint{index:i, point:p})
		series = append(series, trend.Series{Label:strings.TrimSpace(p.Ref()+" "+p.Name), Unit:p.Unit})
		i += f.width
	}
	if len(selected)==0 { return }
	owner := ws.session
	c := &trendCapture{points:selected, buffer:trend.New(fmt.Sprintf("%s · Slave %d", owner.desc, w.def.Slave), series)}
	w.mu.Lock()
	w.trend = c
	w.mu.Unlock()
	ws.openTrendViewer(c.buffer.Snapshot, c.buffer.Revision, func() bool {
		w.mu.Lock()
		active := w.trend == c
		w.mu.Unlock()
		return active && ws.session == owner
	}, func() {
		w.mu.Lock()
		if w.trend == c { w.trend = nil }
		w.mu.Unlock()
	})
}

func (ws *Workspace) openTrendArchive() {
	if ws.trendWin != nil { ws.trendWin.Show(); ws.trendWin.RequestFocus(); return }
	d := dialog.NewFileOpen(func(rc fyne.URIReadCloser, err error) {
		if err != nil { dialog.ShowError(err, ws.win); return }
		if rc == nil { return }
		ws.fileTask(ws.win, "打开趋势历史", "正在读取趋势 JSON…", func(ctx context.Context) (func(), error) {
			raw, err := readLimited(ctx, rc, 8<<20, "趋势文件")
			if err != nil { return nil, err }
			doc, err := trend.Decode(raw)
			if err != nil { return nil, err }
			return func() {
				if ws.trendWin != nil { return }
				ws.openTrendViewer(func() trend.Document { return doc }, func() uint64 { return 0 }, func() bool { return false }, func(){})
			}, nil
		})
	}, ws.win)
	d.Show()
}

var trendColors = []color.RGBA{
	{91,192,235,255},{255,192,80,255},{109,211,141,255},{241,133,161,255},
	{183,162,241,255},{73,215,207,255},{255,147,100,255},{213,225,244,255},
}

func drawTrend(doc trend.Document, width, height int) image.Image {
	width, height = max(1,min(width,2048)), max(1,min(height,1024))
	img := image.NewRGBA(image.Rect(0,0,width,height))
	draw.Draw(img,img.Bounds(),image.NewUniform(color.RGBA{31,38,48,255}),image.Point{},draw.Src)
	if width<40 || height<40 { return img }
	line := func(x0,y0,x1,y1 int, c color.RGBA) {
		dx, dy := int(math.Abs(float64(x1-x0))), -int(math.Abs(float64(y1-y0)))
		sx, sy := -1,-1
		if x0<x1 { sx=1 }; if y0<y1 { sy=1 }
		e := dx+dy
		for {
			img.SetRGBA(x0,y0,c)
			if x0==x1 && y0==y1 { break }
			e2:=2*e
			if e2>=dy { e+=dy; x0+=sx }
			if e2<=dx { e+=dx; y0+=sy }
		}
	}
	left,right,top,bottom := 12,width-13,12,height-13
	for i:=0;i<=4;i++ {
		y:=top+(bottom-top)*i/4
		line(left,y,right,y,color.RGBA{65,77,91,255})
	}
	lo,hi:=math.Inf(1),math.Inf(-1)
	var first,last time.Time
	for _, row:=range doc.Samples {
		if first.IsZero() || row.Time.Before(first) { first=row.Time }
		if last.IsZero() || row.Time.After(last) { last=row.Time }
		for _, s:=range row.Values { if v,ok:=trend.Number(s);ok { lo=min(lo,v);hi=max(hi,v) } }
	}
	if math.IsInf(lo,0) { return img }
	scale:=max(math.Abs(lo),math.Abs(hi),1)
	low,high:=lo/scale,hi/scale
	if low==high { low-=0.01;high+=0.01 }
	duration:=last.Sub(first)
	for i:=range doc.Series {
		var prevX,prevY int
		valid:=false
		for _, row:=range doc.Samples {
			if i>=len(row.Values) { valid=false;continue }
			v,ok:=trend.Number(row.Values[i])
			if !ok { valid=false;continue }
			x:=left
			if duration>0 { x+=int(float64(right-left)*float64(row.Time.Sub(first))/float64(duration)) }
			y:=bottom-int(float64(bottom-top)*(v/scale-low)/(high-low))
			x,y=max(left,min(right,x)),max(top,min(bottom,y))
			if valid { line(prevX,prevY,x,y,trendColors[i%len(trendColors)]) }
			img.SetRGBA(x,y,trendColors[i%len(trendColors)])
			prevX,prevY,valid=x,y,true
		}
	}
	return img
}

func (ws *Workspace) openTrendViewer(snapshot func() trend.Document, revision func() uint64, active func() bool, cleanup func()) {
	win:=ws.app.NewWindow("实时趋势 / 历史数据")
	ws.trendWin=win
	var current atomic.Pointer[trend.Document]
	current.Store(new(trend.Document))
	raster:=canvas.NewRaster(func(w,h int) image.Image { return drawTrend(*current.Load(),w,h) })
	raster.SetMinSize(fyne.NewSize(480,220))
	from,to:=widget.NewEntry(),widget.NewEntry()
	from.SetPlaceHolder("开始 RFC3339（可空）")
	to.SetPlaceHolder("结束 RFC3339（可空）")
	info,legend,axis:=widget.NewLabel(""),widget.NewLabel(""),widget.NewLabel("")
	for _, l:=range []*widget.Label{info,legend,axis} { l.Wrapping=fyne.TextWrapWord }
	var lastRevision uint64
	var lastActive bool
	filterTime:=func(s string)(time.Time,error){
		if strings.TrimSpace(s)=="" { return time.Time{},nil }
		return time.Parse(time.RFC3339Nano,strings.TrimSpace(s))
	}
	refresh:=func(force bool) bool {
		rev,on:=revision(),active()
		if !force && rev==lastRevision && on==lastActive { return true }
		begin,e1:=filterTime(from.Text);end,e2:=filterTime(to.Text)
		if e1!=nil || e2!=nil || (!begin.IsZero() && !end.IsZero() && begin.After(end)) {
			info.SetText("时间范围无效，请输入带时区 RFC3339，例如 2026-12-05T12:00:00+08:00")
			return false
		}
		d:=snapshot().Between(begin,end)
		lastRevision,lastActive=rev,on
		current.Store(&d)
		raster.Refresh()
		var names []string
		for i,s:=range d.Series {
			c:=trendColors[i%len(trendColors)]
			names=append(names,fmt.Sprintf("%s [%02X%02X%02X] %s",s.Label,c.R,c.G,c.B,s.Unit))
		}
		legend.SetText(strings.Join(names,"\n"))
		mode:="离线 / 已停止"
		if on { mode="实时采样" }
		info.SetText(fmt.Sprintf("%s · %s · %d 条 / 最多 %d 条；空值断线；64位整数曲线为近似值，文件保留精确文本",d.Target,mode,len(d.Samples),trend.MaxSamples))
		lo,hi:=math.Inf(1),math.Inf(-1)
		for _,row:=range d.Samples { for _,s:=range row.Values { if v,ok:=trend.Number(s);ok { lo=min(lo,v);hi=max(hi,v) } } }
		if len(d.Samples)>0 && !math.IsInf(lo,0) {
			axis.SetText(fmt.Sprintf("%s — %s · 最小 %.6g / 最大 %.6g",d.Samples[0].Time.Format(time.RFC3339),d.Samples[len(d.Samples)-1].Time.Format(time.RFC3339),lo,hi))
		} else { axis.SetText("暂无有效数值") }
		return true
	}
	export:=func(format string){
		if !refresh(true) { return }
		d:=*current.Load()
		data,err:=d.Export(format)
		if err!=nil { dialog.ShowError(err,win);return }
		save:=dialog.NewFileSave(func(wc fyne.URIWriteCloser,err error){
			if err!=nil { dialog.ShowError(err,win);return }
			if wc==nil { return }
			ws.fileTask(win,"保存趋势","正在写入趋势文件…",func(ctx context.Context)(func(),error){ return nil,writeAll(ctx,wc,data) })
		},win)
		save.SetFileName(ws.trendExportName(time.Now(), format))
		save.Show()
	}
	header:=container.NewVBox(info,container.NewGridWithColumns(2,from,to),container.NewHBox(widget.NewButton("查询 / 刷新",func(){refresh(true)}),widget.NewButton("CSV",func(){export("csv")}),widget.NewButton("Excel",func(){export("xlsx")}),widget.NewButton("JSON",func(){export("json")})))
	win.SetContent(container.NewBorder(header,container.NewVBox(axis,legend),nil,nil,raster))
	ws.trendRefresh=func(){refresh(false)}
	refresh(true)
	ws.showTool(win,"trend",fyne.NewSize(840,560),func(){ cleanup(); ws.trendWin=nil;ws.trendRefresh=nil })
}
