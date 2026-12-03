package ui

import (
	"fyne.io/fyne/v2/storage"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"
	"io"
	"modbus-ai-studio/internal/modbus"
	"modbus-ai-studio/internal/recorder"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestHistoryOpenSnapshotFixture(t *testing.T) {
	fixture := os.Getenv("MODBUS_HISTORY_FIXTURE")
	if fixture == "" {
		fixture = filepath.Join(t.TempDir(), "fixture.db")
		source, err := recorder.Open(fixture)
		if err != nil {
			t.Fatal(err)
		}
		_, err = source.StartSession(modbus.ModeTCP, "fixture:502", 1)
		if err != nil {
			t.Fatal(err)
		}
		if err = source.Close(); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(t.TempDir(), "packets.db")
	r, err := recorder.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	SetRecorder(r, path, nil)
	t.Cleanup(func() { SetRecorder(nil, "", nil); r.Close() })
	dir := t.TempDir()
	dst := filepath.Join(dir, "source.db")
	in, err := os.Open(fixture)
	if err != nil {
		t.Fatal(err)
	}
	out, err := os.Create(dst)
	if err != nil {
		t.Fatal(err)
	}
	_, err = io.Copy(out, in)
	in.Close()
	out.Close()
	if err != nil {
		t.Fatal(err)
	}
	a := test.NewTempApp(t)
	a.Preferences().SetString("fyne:fileDialogLastFolder", storage.NewFileURI(dir).String())
	ws := openWS(t, a, false)
	locked(ws.openHistory)
	locked(func() { findButtons(ws.historyWin.Content(), "打开文件…")[0].OnTapped() })
	locked(func() {
		popup := ws.historyWin.Canvas().Overlays().Top()
		if popup == nil {
			t.Fatal("picker missing")
		}
		var files *widget.List
		for _, o := range pickerObjects(popup) {
			if l, ok := o.(*widget.List); ok {
				for i := 0; i < l.Length(); i++ {
					item := l.CreateItem()
					l.UpdateItem(i, item)
					for _, x := range pickerObjects(item) {
						if label, ok := x.(*widget.Label); ok && label.Text == "source.db" {
							files = l
							files.Select(i)
							break
						}
					}
				}
			}
		}
		if files == nil {
			t.Fatal("file missing")
		}
		for _, o := range pickerObjects(popup) {
			if b, ok := o.(*widget.Button); ok && b.Text == "打开" && !b.Disabled() {
				test.Tap(b)
				return
			}
		}
		t.Fatal("open button missing")
	})
	waitFor(t, 30*time.Second, "历史加载完成", func() bool {
		for _, l := range findLabels(ws.historyWin.Content()) {
			if strings.Contains(l.Text, "报文共 ") {
				return true
			}
			if strings.Contains(l.Text, "读取失败") {
				t.Fatal(l.Text)
			}
		}
		return false
	})
}
