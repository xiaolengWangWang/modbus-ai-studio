package platform

import (
	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/theme"
)

const (
	prefDesktopTextSize = "desktop.text-size"
	defaultDesktopTextSize = 12
)

// DesktopTextSizes returns supported logical font sizes. A bounded selection
// protects compact industrial workspaces from invalid or excessive settings.
func DesktopTextSizes() []int {
	return []int{12, 13, 14}
}

func validDesktopTextSize(size int) bool {
	return size >= 12 && size <= 14
}

func DesktopTextSize(app fyne.App) int {
	size := app.Preferences().IntWithFallback(prefDesktopTextSize, defaultDesktopTextSize)
	if !validDesktopTextSize(size) {
		return defaultDesktopTextSize
	}
	return size
}

// SaveDesktopTextSize changes only the next-start preference. It never changes
// current widget geometry, restarts the program, or disconnects a device.
func SaveDesktopTextSize(app fyne.App, size int) {
	if validDesktopTextSize(size) {
		app.Preferences().SetInt(prefDesktopTextSize, size)
	}
}

// desktopTextTheme scales the semantic text sizes without modifying font
// resources, palette, borders or the DPI scaling applied by the platform.
type desktopTextTheme struct {
	fyne.Theme
	size int
}

func (t desktopTextTheme) Size(name fyne.ThemeSizeName) float32 {
	switch name {
	case theme.SizeNameText, theme.SizeNameHeadingText, theme.SizeNameSubHeadingText, theme.SizeNameCaptionText:
		return t.Theme.Size(name) + float32(t.size-defaultDesktopTextSize)
	default:
		return t.Theme.Size(name)
	}
}
