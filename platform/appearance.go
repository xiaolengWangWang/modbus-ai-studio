package platform

import (
	"image/color"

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
		{"light", "经典浅色"},
		{"dark", "深色"},
		{"industrial-blue", "工业蓝"},
		{"high-contrast", "高对比度"},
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

// SaveWindowsAppearance only persists the next-start selection. Never restart
// or recreate a live industrial connection for a cosmetic setting.
func SaveWindowsAppearance(app fyne.App, id string) {
	if validWindowsAppearance(id) {
		app.Preferences().SetString(prefWindowsAppearance, id)
	}
}

type windowsAppearanceTheme struct {
	fyne.Theme
	mode string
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
}

func (t windowsAppearanceTheme) Color(name fyne.ThemeColorName, variant fyne.ThemeVariant) color.Color {
	mode := t.mode
	if mode == "system" || !validWindowsAppearance(mode) {
		mode = "dark"
		if variant == theme.VariantLight {
			mode = "light"
		}
	}
	p := appearancePalettes[mode]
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
	if mode == "light" {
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
	if compact, ok := th.(compactDesktopTheme); ok {
		th = compact.Theme
	}
	_, ok := th.(windowsAppearanceTheme)
	return ok
}

func applyWindowsAppearance(app fyne.App, base fyne.Theme) {
	if base == nil {
		base = theme.DefaultTheme()
	}
	applyCompactDesktopTheme(app, windowsAppearanceTheme{Theme: base, mode: WindowsAppearance(app)})
}
