package platform

import (
	"image/color"
	"math"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/theme"
)

func TestWindowsAppearancePreference(t *testing.T) {
	a := test.NewTempApp(t)
	if WindowsAppearance(a) != "system" {
		t.Fatal("default appearance must follow system")
	}
	for _, option := range WindowsAppearanceOptions() {
		SaveWindowsAppearance(a, option.ID)
		if WindowsAppearance(a) != option.ID {
			t.Fatalf("appearance %s was not saved", option.ID)
		}
	}
	SaveWindowsAppearance(a, "invalid")
	if WindowsAppearance(a) != "high-contrast" {
		t.Fatal("invalid selection replaced valid preference")
	}
	a.Preferences().SetString(prefWindowsAppearance, "unknown")
	if WindowsAppearance(a) != "system" {
		t.Fatal("unknown persisted mode must follow system")
	}
}

func TestWindowsAppearanceColorsAndFonts(t *testing.T) {
	a := test.NewTempApp(t)
	base := theme.DefaultTheme()
	contrast := func(a, b color.Color) float64 {
		lum := func(c color.Color) float64 {
			v := color.NRGBAModel.Convert(c).(color.NRGBA)
			lin := func(n uint8) float64 {
				x := float64(n) / 255
				if x <= .04045 {
					return x / 12.92
				}
				return math.Pow((x+.055)/1.055, 2.4)
			}
			return .2126*lin(v.R) + .7152*lin(v.G) + .0722*lin(v.B)
		}
		x, y := lum(a), lum(b)
		return (max(x, y)+.05)/(min(x, y)+.05)
	}
	for _, option := range WindowsAppearanceOptions() {
		SaveWindowsAppearance(a, option.ID)
		applyWindowsAppearance(a, base)
		th := a.Settings().Theme()
		for _, variant := range []fyne.ThemeVariant{theme.VariantLight, theme.VariantDark} {
			for _, surface := range []fyne.ThemeColorName{theme.ColorNameBackground, theme.ColorNameInputBackground, theme.ColorNameButton} {
				if got := contrast(th.Color(theme.ColorNameForeground, variant), th.Color(surface, variant)); got < 4.5 {
					t.Errorf("%s variant %d %s contrast %.2f", option.ID, variant, surface, got)
				}
			}
		}
		if th.Font(fyne.TextStyle{Monospace: true}) != base.Font(fyne.TextStyle{Monospace: true}) || th.Size(theme.SizeNameText) != 12 {
			t.Fatalf("%s changed font or compact size", option.ID)
		}
	}
}
