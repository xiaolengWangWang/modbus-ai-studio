package platform

import (
	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/theme"
)

// compactDesktopTheme keeps the native palette and font resources while reducing
// chrome and text sizes consistently on Windows, macOS and Linux. Sizes are
// logical Fyne units; the platform still applies display scaling.
type compactDesktopTheme struct{ fyne.Theme }

func (t compactDesktopTheme) Size(name fyne.ThemeSizeName) float32 {
	switch name {
	case theme.SizeNameText:
		return 12
	case theme.SizeNameHeadingText:
		return 20
	case theme.SizeNameSubHeadingText:
		return 16
	case theme.SizeNameCaptionText:
		return 10
	case theme.SizeNamePadding:
		return 3
	case theme.SizeNameInnerPadding:
		return 5
	case theme.SizeNameLineSpacing:
		return 2
	}
	return t.Theme.Size(name)
}

func applyCompactDesktopTheme(app fyne.App, base fyne.Theme) {
	if base == nil {
		base = theme.DefaultTheme()
	}
	var applied fyne.Theme = compactDesktopTheme{base}
	if size := DesktopTextSize(app); size != defaultDesktopTextSize {
		applied = desktopTextTheme{Theme: applied, size: size}
	}
	app.Settings().SetTheme(applied)
}
