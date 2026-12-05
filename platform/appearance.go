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

func (t windowsAppearanceTheme) Color(name fyne.ThemeColorName, variant fyne.ThemeVariant) color.Color {
	switch t.mode {
	case "light":
		variant = theme.VariantLight
	case "dark", "industrial-blue", "high-contrast":
		variant = theme.VariantDark
	}
	// Keep semantic warning/error/success colors and native fonts. The two
	// custom palettes only change surfaces and neutral foregrounds.
	if t.mode == "industrial-blue" || t.mode == "high-contrast" {
		blue := t.mode == "industrial-blue"
		switch name {
		case theme.ColorNameBackground, theme.ColorNameMenuBackground, theme.ColorNameOverlayBackground:
			if blue {
				return rgb(18, 33, 51)
			}
			return rgb(0, 0, 0)
		case theme.ColorNameInputBackground, theme.ColorNameHeaderBackground, theme.ColorNameButton, theme.ColorNameDisabledButton:
			if blue {
				return rgb(30, 49, 71)
			}
			return rgb(24, 24, 24)
		case theme.ColorNameForeground:
			return rgb(255, 255, 255)
		case theme.ColorNameDisabled, theme.ColorNamePlaceHolder:
			if blue {
				return rgb(184, 202, 222)
			}
			return rgb(205, 205, 205)
		case theme.ColorNameInputBorder, theme.ColorNameSeparator:
			if blue {
				return rgb(112, 145, 178)
			}
			return rgb(220, 220, 220)
		}
	}
	return t.Theme.Color(name, variant)
}

func rgb(r, g, b uint8) color.NRGBA {
	return color.NRGBA{R: r, G: g, B: b, A: 255}
}

func applyWindowsAppearance(app fyne.App, base fyne.Theme) {
	if base == nil {
		base = theme.DefaultTheme()
	}
	applyCompactDesktopTheme(app, windowsAppearanceTheme{Theme: base, mode: WindowsAppearance(app)})
}
