package platform

import (
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/theme"
)

func TestCompactDesktopThemeSizes(t *testing.T) {
	base := theme.DefaultTheme()
	th := compactDesktopTheme{base}
	for name, want := range map[fyne.ThemeSizeName]float32{
		theme.SizeNameText: 12,
		theme.SizeNameCaptionText: 10,
		theme.SizeNamePadding: 3,
		theme.SizeNameInnerPadding: 5,
		theme.SizeNameLineSpacing: 2,
	} {
		if got := th.Size(name); got != want {
			t.Errorf("theme size %s = %v, want %v", name, got, want)
		}
	}
	if th.Font(fyne.TextStyle{Monospace: true}) != base.Font(fyne.TextStyle{Monospace: true}) {
		t.Fatal("compact theme must preserve the monospace font")
	}
}
