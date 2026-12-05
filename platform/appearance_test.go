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
	last := WindowsAppearance(a)
	SaveWindowsAppearance(a, "invalid")
	if WindowsAppearance(a) != last {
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
			surfaces := []fyne.ThemeColorName{theme.ColorNameBackground, theme.ColorNameInputBackground, theme.ColorNameHeaderBackground, theme.ColorNameButton}
			for _, surface := range surfaces {
				for _, ink := range []fyne.ThemeColorName{theme.ColorNameForeground, theme.ColorNamePlaceHolder, theme.ColorNameDisabled, theme.ColorNamePrimary, theme.ColorNameSuccess, theme.ColorNameWarning, theme.ColorNameError} {
					if got := contrast(th.Color(ink, variant), th.Color(surface, variant)); got < 4.5 {
						t.Errorf("%s variant %d %s on %s contrast %.2f", option.ID, variant, ink, surface, got)
					}
				}
			}
			for _, state := range []fyne.ThemeColorName{theme.ColorNameSelection, theme.ColorNameHover, theme.ColorNamePressed} {
				if got := contrast(th.Color(theme.ColorNameForeground, variant), th.Color(state, variant)); got < 4.5 {
					t.Errorf("%s %s text contrast %.2f", option.ID, state, got)
				}
			}
			if got := contrast(th.Color(theme.ColorNameInputBorder, variant), th.Color(theme.ColorNameInputBackground, variant)); got < 3 {
				t.Errorf("%s input border contrast %.2f", option.ID, got)
			}
			for _, pair := range [][2]fyne.ThemeColorName{
				{theme.ColorNameForegroundOnPrimary, theme.ColorNamePrimary},
				{theme.ColorNameForegroundOnSuccess, theme.ColorNameSuccess},
				{theme.ColorNameForegroundOnWarning, theme.ColorNameWarning},
				{theme.ColorNameForegroundOnError, theme.ColorNameError},
			} {
				if got := contrast(th.Color(pair[0], variant), th.Color(pair[1], variant)); got < 4.5 {
					t.Errorf("%s %s on %s contrast %.2f", option.ID, pair[0], pair[1], got)
				}
			}
		}
		if th.Font(fyne.TextStyle{Monospace: true}) != base.Font(fyne.TextStyle{Monospace: true}) || th.Size(theme.SizeNameText) != 12 {
			t.Fatalf("%s changed font or compact size", option.ID)
		}
	}
}

// Following the system should select exactly the corresponding optimized palette.
func TestWindowsAppearanceFollowsSystemVariant(t *testing.T) {
	a := test.NewTempApp(t)
	base := theme.DefaultTheme()
	system := windowsAppearanceTheme{Theme: base, mode: "system"}
	for _, tc := range []struct {
		variant fyne.ThemeVariant
		mode string
	}{{theme.VariantLight, "light"}, {theme.VariantDark, "dark"}} {
		explicit := windowsAppearanceTheme{Theme: base, mode: tc.mode}
		for _, name := range []fyne.ThemeColorName{theme.ColorNameBackground, theme.ColorNameInputBackground, theme.ColorNameForeground, theme.ColorNamePrimary} {
			if system.Color(name, tc.variant) != explicit.Color(name, tc.variant) {
				t.Fatalf("system variant %d differs from %s for %s", tc.variant, tc.mode, name)
			}
		}
	}
	SaveWindowsAppearance(a, "light")
	applyWindowsAppearance(a, base)
	if !HasWindowsAppearance(a.Settings().Theme()) || HasWindowsAppearance(base) {
		t.Fatal("Windows palette identification must not include unmodified themes")
	}
}

// Avoid pure-white panels, pure-black panels and pure black/white main ink.
// This is a palette guard, not a claim about a monitor's actual luminance.
func TestWindowsAppearanceLowGlarePalette(t *testing.T) {
	for id, p := range appearancePalettes {
		for _, v := range []uint32{p.background, p.input, p.header, p.button, p.foreground} {
			if v == 0x000000 || v == 0xFFFFFF {
				t.Errorf("%s contains a pure black/white surface or main text", id)
			}
		}
		if p.background == p.input || p.input == p.header || p.input == p.button {
			t.Errorf("%s loses visual separation between field and workspace", id)
		}
	}
}

// Ensure every saved mode has exactly one menu option and palette (except system).
func TestWindowsAppearanceOptionsCoverPalettes(t *testing.T) {
	seen := map[string]bool{}
	for _, option := range WindowsAppearanceOptions() {
		if seen[option.ID] || option.Label == "" {
			t.Fatalf("duplicate ID or empty appearance label: %q", option.ID)
		}
		seen[option.ID] = true
		if option.ID != "system" {
			if _, ok := appearancePalettes[option.ID]; !ok {
				t.Fatalf("missing palette for %q", option.ID)
			}
		}
	}
	if !seen["system"] || len(seen) != len(appearancePalettes)+1 || len(seen) != 10 {
		t.Fatalf("expected nine palettes plus system, got %d choices and %d palettes", len(seen), len(appearancePalettes))
	}
	for id := range appearancePalettes {
		if !seen[id] {
			t.Fatalf("palette %q missing from menu", id)
		}
	}
}

func TestLiveWindowsAppearanceRetainsActiveThemeResources(t *testing.T) {
	a := test.NewTempApp(t)
	SaveDesktopTextSize(a,13)
	SaveWindowsAppearance(a,"sand")
	applyWindowsAppearance(a,theme.DefaultTheme())
	held:=a.Settings().Theme()
	before:=held.Color(theme.ColorNameBackground,theme.VariantLight)
	font:=held.Font(fyne.TextStyle{Monospace:true})
	SaveDesktopTextSize(a,14) // next-start preference must not alter active geometry
	if !ChangeWindowsAppearance(a,"industrial-blue") {t.Fatal("live theme rejected")}
	if held.Color(theme.ColorNameBackground,theme.VariantLight)==before ||
		held.Color(theme.ColorNameBackground,theme.VariantLight)!=a.Settings().Theme().Color(theme.ColorNameBackground,theme.VariantLight) {
		t.Fatal("retained theme overrides did not follow palette")
	}
	if held.Size(theme.SizeNameText)!=13 || a.Settings().Theme().Size(theme.SizeNameText)!=13 || held.Font(fyne.TextStyle{Monospace:true})!=font {
		t.Fatal("live palette switch changed active size or font")
	}
	if ChangeWindowsAppearance(a,"invalid") || WindowsAppearance(a)!="industrial-blue" {
		t.Fatal("invalid palette replaced selection")
	}
}
