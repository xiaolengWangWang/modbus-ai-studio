package platform

import (
	"image/color"
	"sync/atomic"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/theme"
)

const prefWindowsAppearance = "windows.appearance"

type AppearanceOption struct {
	ID, Label string
}

// WindowsAppearanceOptions returns a new slice so callers cannot mutate the choices.
func WindowsAppearanceOptions() []AppearanceOption {
	return []AppearanceOption{
		{"system", "跟随系统"},
		{"light", "柔和浅色"},
		{"sand", "暖砂米色"},
		{"mist-blue", "雾霭蓝"},
		{"sage", "鼠尾草绿"},
		{"lavender", "雾紫灰"},
		{"dark", "柔和深色"},
		{"warm-night", "暖夜棕灰"},
		{"industrial-blue", "工业蓝"},
		{"high-contrast", "柔和高对比度"},
	}
}

func validWindowsAppearance(id string) bool {
	for _, option := range WindowsAppearanceOptions() {
		if option.ID == id {
			return true
		}
	}
	return false
}

func WindowsAppearance(app fyne.App) string {
	id := app.Preferences().StringWithFallback(prefWindowsAppearance, "system")
	if !validWindowsAppearance(id) {
		return "system"
	}
	return id
}

// SaveWindowsAppearance persists the selection. It never restarts the app.
func SaveWindowsAppearance(app fyne.App, id string) {
	if validWindowsAppearance(id) {
		app.Preferences().SetString(prefWindowsAppearance, id)
	}
}

type windowsAppearanceTheme struct {
	fyne.Theme
	mode string
}

// Keep a stable delegate because Fyne ThemeOverride instances retain the
// theme they were created with. Only palette selection is mutable; fonts and
// logical sizes remain unchanged for every open window.
type liveWindowsAppearance struct {
	fyne.Theme
	mode atomic.Pointer[string]
}

func (t *liveWindowsAppearance) Color(name fyne.ThemeColorName, variant fyne.ThemeVariant) color.Color {
	return (windowsAppearanceTheme{Theme:t.Theme,mode:*t.mode.Load()}).Color(name,variant)
}

func windowsAppearanceBase(th fyne.Theme) fyne.Theme {
	if text, ok := th.(desktopTextTheme); ok { th = text.Theme }
	if compact, ok := th.(compactDesktopTheme); ok { th = compact.Theme }
	return th
}

// ChangeWindowsAppearance must run on the GUI thread. Reapply the active
// theme to notify Fyne's settings listeners, not a newly saved text size.
func ChangeWindowsAppearance(app fyne.App, id string) bool {
	if !validWindowsAppearance(id) { return false }
	th := app.Settings().Theme()
	live, ok := windowsAppearanceBase(th).(*liveWindowsAppearance)
	if !ok { return false }
	live.mode.Store(&id)
	app.Settings().SetTheme(th)
	SaveWindowsAppearance(app,id)
	return true
}

// Each palette uses opaque surfaces, with distinct input, header and button
// colors. Text and semantic colors are chosen against the entire surface set,
// not just the window background.
type appearancePalette struct {
	background, input, header, button uint32
	foreground, muted, border, primary uint32
	success, warning, failure uint32
	selection, pressed, hover uint32
	onAccent uint32
}

var appearancePalettes = map[string]appearancePalette{
	"light": {
		0xE8EAE8, 0xF3F4F1, 0xDCE3E5, 0xE1E6E5,
		0x24303A, 0x485964, 0x697C89, 0x285986,
		0x22633E, 0x784B13, 0xA1323C,
		0xD5E1EC, 0xC7D7E3, 0xDCE5EA, 0xF5F4EF,
	},
	"dark": {
		0x20262D, 0x293139, 0x303B45, 0x34414C,
		0xD8DFE6, 0xBBC5CF, 0x8093A4, 0x98BFE5,
		0x99D4AD, 0xE3C18A, 0xEEA7A7,
		0x394B5D, 0x405467, 0x354452, 0x20262D,
	},
	"industrial-blue": {
		0x1D2B39, 0x26394A, 0x30465A, 0x354C60,
		0xDCE5ED, 0xC1CED9, 0x8BA2B6, 0x9BC3E7,
		0x9ED5B6, 0xE3C28D, 0xEEA8AD,
		0x3D546C, 0x435C73, 0x384E63, 0x20262D,
	},
	"high-contrast": {
		0x191D22, 0x22272D, 0x2A3037, 0x303840,
		0xE7E8E5, 0xCDD2D6, 0xA9B2BA, 0xE0C684,
		0xA9DEB8, 0xE7C58D, 0xF0ADAD,
		0x39434E, 0x414E5B, 0x35404A, 0x20262D,
	},
	"sand": {
		0xE8E1D4, 0xF2ECE1, 0xDCD4C6, 0xE2DACD,
		0x34312B, 0x534C40, 0x81725C, 0x775227,
		0x28613F, 0x774811, 0x96343D,
		0xDCD4BE, 0xCFC5AC, 0xE6DDCD, 0xF5EFE3,
	},
	"mist-blue": {
		0xDCE5EB, 0xEAF0F3, 0xD1DDE6, 0xD7E2E9,
		0x253746, 0x455C6E, 0x647C90, 0x285B87,
		0x256442, 0x784A12, 0x9F343E,
		0xC8DBE9, 0xBCD0E1, 0xD4E3EE, 0xF1F4F5,
	},
	"sage": {
		0xDFE7DE, 0xEDF1E8, 0xD0DCD1, 0xD8E3D7,
		0x2B382F, 0x485C4E, 0x687F6D, 0x3A614D,
		0x24613B, 0x764B12, 0x9A343E,
		0xC9DDCC, 0xBCD1C0, 0xD6E4D5, 0xF1F3EB,
	},
	"lavender": {
		0xE5E0E9, 0xF0EBF3, 0xDAD2E2, 0xDFD8E7,
		0x363043, 0x554B64, 0x7B6C8A, 0x635080,
		0x24613D, 0x784811, 0x9B3544,
		0xD9CDE5, 0xCCBFD9, 0xE1D7EA, 0xF3EDF5,
	},
	"warm-night": {
		0x292725, 0x34312D, 0x3C3731, 0x433D36,
		0xE4DCD0, 0xC9BEB0, 0xA29686, 0xD9BC90,
		0xA0D0AD, 0xE6C18A, 0xE9A7A7,
		0x4B443B, 0x554B40, 0x464039, 0x292725,
	},
}

func (t windowsAppearanceTheme) Color(name fyne.ThemeColorName, variant fyne.ThemeVariant) color.Color {
	mode := t.mode
	p, ok := appearancePalettes[mode]
	if !ok { // Follow the system for "system" and unknown saved preferences.
		mode = "dark"
		if variant == theme.VariantLight {
			mode = "light"
		}
		p = appearancePalettes[mode]
	}
	switch name {
	case theme.ColorNameBackground:
		return appearanceRGB(p.background)
	case theme.ColorNameInputBackground, theme.ColorNameOverlayBackground, theme.ColorNameMenuBackground:
		return appearanceRGB(p.input)
	case theme.ColorNameHeaderBackground:
		return appearanceRGB(p.header)
	case theme.ColorNameButton, theme.ColorNameDisabledButton:
		return appearanceRGB(p.button)
	case theme.ColorNameForeground:
		return appearanceRGB(p.foreground)
	case theme.ColorNameDisabled, theme.ColorNamePlaceHolder:
		return appearanceRGB(p.muted)
	case theme.ColorNameInputBorder, theme.ColorNameInnerWindowBorder, theme.ColorNameInnerWindowBorderInactive, theme.ColorNameSeparator, theme.ColorNameScrollBar:
		return appearanceRGB(p.border)
	case theme.ColorNamePrimary, theme.ColorNameHyperlink, theme.ColorNameFocus:
		return appearanceRGB(p.primary)
	case theme.ColorNameSuccess:
		return appearanceRGB(p.success)
	case theme.ColorNameWarning:
		return appearanceRGB(p.warning)
	case theme.ColorNameError:
		return appearanceRGB(p.failure)
	case theme.ColorNameForegroundOnPrimary, theme.ColorNameForegroundOnSuccess, theme.ColorNameForegroundOnWarning, theme.ColorNameForegroundOnError:
		return appearanceRGB(p.onAccent)
	case theme.ColorNameSelection:
		return appearanceRGB(p.selection)
	case theme.ColorNamePressed:
		return appearanceRGB(p.pressed)
	case theme.ColorNameHover:
		return appearanceRGB(p.hover)
	case theme.ColorNameScrollBarBackground:
		return appearanceRGB(p.background)
	}
	switch mode {
	case "light", "sand", "mist-blue", "sage", "lavender":
		return t.Theme.Color(name, theme.VariantLight)
	}
	return t.Theme.Color(name, theme.VariantDark)
}

func appearanceRGB(v uint32) color.NRGBA {
	return color.NRGBA{R: uint8(v >> 16), G: uint8(v >> 8), B: uint8(v), A: 255}
}

// HasWindowsAppearance reports whether the applied theme is our Windows
// palette. A saved next-start preference is deliberately not consulted here.
func HasWindowsAppearance(th fyne.Theme) bool {
	switch windowsAppearanceBase(th).(type) {
	case windowsAppearanceTheme, *liveWindowsAppearance:
		return true
	}
	return false
}

func applyWindowsAppearance(app fyne.App, base fyne.Theme) {
	if base == nil {
		base = theme.DefaultTheme()
	}
	live := &liveWindowsAppearance{Theme:base}
	mode := WindowsAppearance(app)
	live.mode.Store(&mode)
	applyCompactDesktopTheme(app,live)
}
