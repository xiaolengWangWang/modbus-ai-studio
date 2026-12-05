package platform

import (
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/theme"
)

func TestDesktopTextSizePreferenceAndTheme(t *testing.T) {
	a := test.NewTempApp(t)
	base := theme.DefaultTheme()
	if got := DesktopTextSize(a); got != 12 {
		t.Fatalf("default size = %d", got)
	}
	applyCompactDesktopTheme(a, base)
	initial := a.Settings().Theme()
	for _, size := range DesktopTextSizes() {
		SaveDesktopTextSize(a, size)
		if got := DesktopTextSize(a); got != size {
			t.Fatalf("saved %d, got %d", size, got)
		}
		if a.Settings().Theme().Size(theme.SizeNameText) != 12 {
			t.Fatal("saving size must not change the active theme")
		}
	}
	for _, invalid := range []int{-1, 0, 11, 15, 999} {
		SaveDesktopTextSize(a, invalid)
		if DesktopTextSize(a) != 14 {
			t.Fatal("invalid size replaced a valid preference")
		}
	}
	for _, size := range DesktopTextSizes() {
		SaveDesktopTextSize(a, size)
		applyCompactDesktopTheme(a, base)
		applied := a.Settings().Theme()
		for name, want := range map[fyne.ThemeSizeName]float32{
			theme.SizeNameText: float32(size),
			theme.SizeNameHeadingText: float32(size+8),
			theme.SizeNameSubHeadingText: float32(size+4),
			theme.SizeNameCaptionText: float32(size-2),
			theme.SizeNamePadding: 3,
			theme.SizeNameInnerPadding: 5,
			theme.SizeNameLineSpacing: 2,
		} {
			if got := applied.Size(name); got != want {
				t.Errorf("size %d, %s = %v, want %v", size, name, got, want)
			}
		}
		if applied.Font(fyne.TextStyle{Monospace: true}) != initial.Font(fyne.TextStyle{Monospace: true}) {
			t.Fatal("text size changed font resources")
		}
	}
	a.Preferences().SetInt(prefDesktopTextSize, 1000)
	if DesktopTextSize(a) != 12 {
		t.Fatal("invalid persisted preference must use default")
	}
}

func TestDesktopTextSizePreservesWindowsPalette(t *testing.T) {
	a := test.NewTempApp(t)
	base := theme.DefaultTheme()
	for _, option := range WindowsAppearanceOptions() {
		SaveWindowsAppearance(a, option.ID)
		SaveDesktopTextSize(a, 12)
		applyWindowsAppearance(a, base)
		original := a.Settings().Theme()
		SaveDesktopTextSize(a, 14)
		applyWindowsAppearance(a, base)
		larger := a.Settings().Theme()
		if !HasWindowsAppearance(larger) || larger.Size(theme.SizeNameText) != 14 {
			t.Fatalf("%s lost Windows appearance or text size", option.ID)
		}
		for _, v := range []fyne.ThemeVariant{theme.VariantLight, theme.VariantDark} {
			for _, n := range []fyne.ThemeColorName{theme.ColorNameForeground, theme.ColorNameInputBackground, theme.ColorNameInputBorder, theme.ColorNameSuccess, theme.ColorNameError} {
				if larger.Color(n, v) != original.Color(n, v) {
					t.Errorf("%s changed palette color %s", option.ID, n)
				}
			}
		}
	}
}
