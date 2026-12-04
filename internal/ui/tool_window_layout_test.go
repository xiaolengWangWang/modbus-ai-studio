package ui

import (
	"path/filepath"
	"strings"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/test"

	"modbus-ai-studio/internal/recorder"
)

func TestHistoryLayoutAdaptsToNarrowWindow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "packets.sqlite3")
	r, err := recorder.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	SetRecorder(r, path, nil)
	t.Cleanup(func() { SetRecorder(nil, "", nil); r.Close() })
	ws := openWS(t, test.NewTempApp(t), false)
	locked(func() {
		ws.openHistory()
		w := ws.historyWin
		var panes *container.Split
		for _, obj := range pickerObjects(w.Content()) {
			if s, ok := obj.(*container.Split); ok {
				panes = s
				break
			}
		}
		if panes == nil {
			t.Fatal("历史报文分栏缺失")
		}
		w.Resize(fyne.NewSize(520, 430))
		if panes.Horizontal || panes.Leading.Size().Height <= 0 || panes.Trailing.Size().Height <= 0 {
			t.Fatalf("窄窗应上下显示报文和解析：%v, %v", panes.Leading.Size(), panes.Trailing.Size())
		}
		assertToolButtonsFit(t, w, "打开文件…", "刷新", "故障回看", "复制路径", "所在文件夹")
		w.Resize(fyne.NewSize(900, 620))
		if !panes.Horizontal {
			t.Fatal("窗口放宽后应恢复并排")
		}
	})
}

func TestRequestAndTypeToolControlsFitNarrowWindows(t *testing.T) {
	ws := openWS(t, test.NewTempApp(t), false)
	locked(func() {
		w := ws.app.NewWindow("自定义请求")
		defer w.Close()
		r := &requestTool{ws: ws, win: w}
		w.SetContent(r.build())
		w.Resize(fyne.NewSize(520, 430))
		r.pdu.SetText("03 " + strings.Repeat("00 ", 252))
		if r.view.root.Size().Height < 100 {
			t.Fatalf("长报文挤压了解析区：%v", r.view.root.Size())
		}
		assertToolButtonsFit(t, w, "发送")

		ws.openTypeTool(nil)
		tool := ws.typeTool
		tool.win.Resize(fyne.NewSize(520, 430))
		if tool.table.Size().Height <= 0 {
			t.Fatal("窄窗没有为数据表保留空间")
		}
		assertToolButtonsFit(t, tool.win, "读取", "探测功能码", "应用到当前读取窗口", "新建读取窗口")
	})
}

func assertToolButtonsFit(t *testing.T, w fyne.Window, names ...string) {
	t.Helper()
	viewport := w.Canvas().Size()
	driver := fyne.CurrentApp().Driver()
	for _, name := range names {
		buttons := findButtons(w.Content(), name)
		if len(buttons) != 1 {
			t.Fatalf("找不到工具按钮 %s", name)
		}
		button := buttons[0]
		p, s := driver.AbsolutePositionForObject(button), button.Size()
		if !button.Visible() || p.X < 0 || p.Y < 0 || p.X+s.Width > viewport.Width+1 || p.Y+s.Height > viewport.Height+1 {
			t.Errorf("%s 按钮超出窗口：位置 %v、尺寸 %v、窗口 %v", name, p, s, viewport)
		}
	}
}
