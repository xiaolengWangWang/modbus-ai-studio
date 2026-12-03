package ui

import (
	"os"
	"path/filepath"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/storage"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"
)

func pickerObjects(root fyne.CanvasObject) []fyne.CanvasObject {
	var out []fyne.CanvasObject
	seen := map[fyne.CanvasObject]bool{}
	var visit func(fyne.CanvasObject)
	visit = func(o fyne.CanvasObject) {
		if o == nil || seen[o] {
			return
		}
		seen[o] = true
		out = append(out, o)
		switch v := o.(type) {
		case *fyne.Container:
			for _, child := range v.Objects {
				visit(child)
			}
		case fyne.Widget:
			for _, child := range test.WidgetRenderer(v).Objects() {
				visit(child)
			}
		}
	}
	visit(root)
	return out
}

func TestFileOpenFitsSmallWindow(t *testing.T) {
	a := test.NewTempApp(t)
	a.Preferences().SetString("fyne:fileDialogLastFolder", storage.NewFileURI(t.TempDir()).String())
	w := test.NewWindow(nil)
	defer w.Close()
	w.Resize(fyne.NewSize(520, 405))
	showFileOpen(w, "打开工作区（JSON）", []string{".json"}, func(fyne.URIReadCloser, error) {})
	popup := w.Canvas().Overlays().Top()
	if popup == nil {
		t.Fatal("file picker did not open")
	}
	if size := popup.Size(); size.Width > 520 || size.Height > 405 {
		t.Fatalf("picker exceeds parent: %v", size)
	}
	assertPickerInside(t, popup, w.Canvas().Size())
	snapshotPNG(t, w, "file-open-small.png")
}

func assertPickerInside(t *testing.T, overlay fyne.CanvasObject, canvasSize fyne.Size) {
	t.Helper()
	for _, o := range pickerObjects(overlay) {
		if popup, ok := o.(*widget.PopUp); ok {
			p, s := popup.Position(), popup.Size()
			if p.X < 0 || p.Y < 0 || p.X+s.Width > canvasSize.Width || p.Y+s.Height > canvasSize.Height {
				t.Fatalf("picker at %v size %v exceeds canvas %v", p, s, canvasSize)
			}
			return
		}
	}
	t.Fatal("file picker popup missing")
}

func TestFileOpenStartsInListView(t *testing.T) {
	a := test.NewTempApp(t)
	dir := t.TempDir()
	filename := "long-modbus-point-table-device-register-address-description-2026.csv"
	for _, name := range []string{filename, "ignored.txt"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	a.Preferences().SetString("fyne:fileDialogLastFolder", storage.NewFileURI(dir).String())
	a.Preferences().SetInt("fyne:fileDialogViewLayout", int(dialog.GridView))
	w := test.NewWindow(nil)
	defer w.Close()
	w.Resize(fyne.NewSize(960, 620))
	var opened string
	showFileOpen(w, "导入点表（CSV / XLSX）", []string{".csv", ".xlsx"}, func(rc fyne.URIReadCloser, err error) {
		if err == nil && rc != nil {
			opened = filepath.Base(rc.URI().Path())
			rc.Close()
		}
	})
	popup := w.Canvas().Overlays().Top()
	if popup == nil {
		t.Fatal("file picker did not open")
	}
	if got := a.Preferences().Int(fileDialogViewPreference); got != int(dialog.GridView) {
		t.Fatalf("saved view = %d, want original grid preference", got)
	}
	if size := popup.Size(); size.Width > 960 || size.Height > 620 || size.Width < 500 || size.Height < 300 {
		t.Fatalf("unexpected picker size: %v", size)
	}
	assertPickerInside(t, popup, w.Canvas().Size())
	var files *widget.List
	for _, o := range pickerObjects(popup) {
		if l, ok := o.(*widget.List); ok && l.Length() == 2 {
			item := l.CreateItem()
			l.UpdateItem(1, item)
			for _, child := range pickerObjects(item) {
				if label, ok := child.(*widget.Label); ok && label.Text == filename {
					files = l
				}
			}
		}
	}
	if files == nil {
		t.Fatal("filtered file list does not contain the full CSV filename")
	}
	files.Select(1)
	var openButton *widget.Button
	for _, o := range pickerObjects(popup) {
		if b, ok := o.(*widget.Button); ok && b.Text == "打开" && !b.Disabled() {
			openButton = b
		}
	}
	if openButton == nil {
		t.Fatal("selecting the CSV did not enable Open")
	}
	snapshotPNG(t, w, "file-open.png")
	test.Tap(openButton)
	if opened != filename {
		t.Fatalf("opened %q, want %q", opened, filename)
	}
}
