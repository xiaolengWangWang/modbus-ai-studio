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
		0xF2F5F9, 0xFFFFFF, 0xE5EBF3, 0xE6EDF5,
		0x172B40, 0x4B6075, 0x73869B, 0x1959A6,
		0x176A3D, 0x855000, 0xB32632,
		0xDBE9FB, 0xC9DBF2, 0xE3EDF8, 0xFFFFFF,
	},
	"dark": {
		0x171D25, 0x222C37, 0x293542, 0x2D3B4A,
		0xEDF2F8, 0xB9C7D7, 0x8498AD, 0x91C5FF,
		0x86E5AF, 0xFFD078, 0xFF9C9F,
		0x334D68, 0x3C5268, 0x344454, 0x000000,
	},
	"industrial-blue": {
		0x122133, 0x1E3147, 0x28415A, 0x2B435C,
		0xF0F5FC, 0xB9CFE5, 0x8AABC9, 0x8FCAFF,
		0x85E9B5, 0xFFD17A, 0xFFAAAF,
		0x335676, 0x3D5874, 0x304C66, 0x000000,
	},
	"high-contrast": {
		0x000000, 0x141414, 0x1F1F1F, 0x282828,
		0xFFFFFF, 0xDDDDDD, 0xFFFFFF, 0xFFEB55,
		0x80FFB0, 0xFFCE60, 0xFF9E9E,
		0x363636, 0x454545, 0x333333, 0x000000,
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
