package ui

import (
	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/storage"
)

// Fyne 2.8.1 persists file picker view changes under this preference.
const fileDialogViewPreference = "fyne:fileDialogViewLayout"

// showFileOpen keeps Fyne's file navigation and filtering while giving file names
// enough room. Some platforms replace the Fyne dialog with a native picker.
func showFileOpen(parent fyne.Window, title string, extensions []string, callback func(fyne.URIReadCloser, error)) {
	d := dialog.NewFileOpen(callback, parent)
	d.SetTitleText(title)
	d.SetConfirmText("打开")
	d.SetDismissText("取消")
	d.SetFilter(storage.NewExtensionFileFilter(extensions))
	d.SetView(dialog.ListView)
	prefs := fyne.CurrentApp().Preferences()
	previousView := prefs.IntWithFallback(fileDialogViewPreference, -1)
	previous := parent.Canvas().Overlays().Top()
	d.Show()
	top := parent.Canvas().Overlays().Top()
	if top == nil || top == previous {
		return // The platform handled the dialog without creating a Fyne popup.
	}
	// A saved grid preference takes precedence over the initial view.
	if previousView == int(dialog.GridView) {
		d.SetView(dialog.ListView)
	}
	if previousView < 0 {
		prefs.RemoveValue(fileDialogViewPreference)
	} else {
		prefs.SetInt(fileDialogViewPreference, previousView)
	}
	size := parent.Canvas().Size()
	d.Resize(fyne.NewSize(min(1000, max(0, size.Width-24)), min(700, max(0, size.Height-24))))
	top.Refresh()
}
