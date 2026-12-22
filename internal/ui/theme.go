package ui

import (
	_ "embed"
	"image/color"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/theme"
)

//go:embed assets/diffdeck.svg
var iconSVG []byte

//go:embed assets/fonts/Inter-Regular.ttf
var fontUI []byte

//go:embed assets/fonts/Inter-SemiBold.ttf
var fontUIBold []byte

//go:embed assets/fonts/JetBrainsMonoNL-Regular.ttf
var fontMono []byte

//go:embed assets/fonts/JetBrainsMonoNL-Bold.ttf
var fontMonoBold []byte

// Fonts are embedded so the app looks the same on every machine. The mono face is the
// "no ligatures" build: a diff must show the exact characters that are in the file.
var (
	resUI       = fyne.NewStaticResource("Inter-Regular.ttf", fontUI)
	resUIBold   = fyne.NewStaticResource("Inter-SemiBold.ttf", fontUIBold)
	resMono     = fyne.NewStaticResource("JetBrainsMonoNL-Regular.ttf", fontMono)
	resMonoBold = fyne.NewStaticResource("JetBrainsMonoNL-Bold.ttf", fontMonoBold)
)

// uiSize is the interface text size. Only the code size is configurable.
const uiSize float32 = 13

// AppIcon returns the embedded Diffdeck SVG icon resource.
func AppIcon() fyne.Resource {
	return fyne.NewStaticResource("diffdeck.svg", iconSVG)
}

// Palette holds all color tokens for one theme variant. Never inline colors in widgets.
type Palette struct {
	IsDark      bool
	BgMain      color.NRGBA
	BgSidebar   color.NRGBA
	BgSurface   color.NRGBA
	BgRaised    color.NRGBA
	BgHover     color.NRGBA
	BgSelected  color.NRGBA
	BgHunk      color.NRGBA
	BgGap       color.NRGBA
	BgBanner    color.NRGBA
	Border      color.NRGBA
	Text        color.NRGBA
	TextMuted   color.NRGBA
	TextFaint   color.NRGBA
	OnAccent    color.NRGBA
	Shadow      color.NRGBA
	Scrim       color.NRGBA
	BorderSoft  color.NRGBA
	Accent      color.NRGBA
	AccentSoft  color.NRGBA
	AddLine     color.NRGBA
	AddWord     color.NRGBA
	AddGutter   color.NRGBA
	AddMarker   color.NRGBA
	DelLine     color.NRGBA
	DelWord     color.NRGBA
	DelGutter   color.NRGBA
	DelMarker   color.NRGBA
	Warning     color.NRGBA
	WarningSoft color.NRGBA
	Danger      color.NRGBA
	DangerSoft  color.NRGBA
	Success     color.NRGBA
	Info        color.NRGBA
	ScrollBar   color.NRGBA
	DimOverlay  color.NRGBA
	TokKeyword  color.NRGBA
	TokString   color.NRGBA
	TokComment  color.NRGBA
	TokNumber   color.NRGBA
	TokType     color.NRGBA
	TokFunc     color.NRGBA
	TokPunct    color.NRGBA
	TokAttr     color.NRGBA
	Transparent color.NRGBA
}

// DarkPalette matches spec section 10 exactly.
var DarkPalette = Palette{
	IsDark:      true,
	BgMain:      color.NRGBA{R: 0x1C, G: 0x1C, B: 0x1B, A: 0xFF}, // #1C1C1B
	BgSidebar:   color.NRGBA{R: 0x15, G: 0x15, B: 0x14, A: 0xFF}, // #151514
	BgSurface:   color.NRGBA{R: 0x26, G: 0x26, B: 0x25, A: 0xFF}, // #262625
	BgRaised:    color.NRGBA{R: 0x2E, G: 0x2E, B: 0x2C, A: 0xFF},
	BgHover:     color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0x0E},
	BgSelected:  color.NRGBA{R: 0xD0, G: 0x8A, B: 0x5B, A: 0x28},
	BgHunk:      color.NRGBA{R: 0x22, G: 0x25, B: 0x2A, A: 0xFF},
	BgGap:       color.NRGBA{R: 0x19, G: 0x1A, B: 0x1D, A: 0xFF},
	BgBanner:    color.NRGBA{R: 0x2A, G: 0x25, B: 0x1D, A: 0xFF},
	Border:      color.NRGBA{R: 0x34, G: 0x34, B: 0x32, A: 0xFF}, // #343432
	Text:        color.NRGBA{R: 0xE8, G: 0xE6, B: 0xE1, A: 0xFF}, // #E8E6E1
	TextMuted:   color.NRGBA{R: 0x9C, G: 0x9A, B: 0x94, A: 0xFF}, // #9C9A94
	TextFaint:   color.NRGBA{R: 0x74, G: 0x72, B: 0x6C, A: 0xFF},
	OnAccent:    color.NRGBA{R: 0x1C, G: 0x14, B: 0x0E, A: 0xFF},
	Shadow:      color.NRGBA{R: 0x00, G: 0x00, B: 0x00, A: 0x90},
	Scrim:       color.NRGBA{R: 0x00, G: 0x00, B: 0x00, A: 0x66},
	BorderSoft:  color.NRGBA{R: 0x2A, G: 0x2A, B: 0x28, A: 0xFF},
	Accent:      color.NRGBA{R: 0xD0, G: 0x8A, B: 0x5B, A: 0xFF}, // #D08A5B
	AccentSoft:  color.NRGBA{R: 0xD0, G: 0x8A, B: 0x5B, A: 0x26},
	AddLine:     color.NRGBA{R: 0x17, G: 0x30, B: 0x1F, A: 0xFF}, // #17301F
	AddWord:     color.NRGBA{R: 0x24, G: 0x57, B: 0x3A, A: 0xFF}, // #24573A
	AddGutter:   color.NRGBA{R: 0x13, G: 0x26, B: 0x19, A: 0xFF},
	AddMarker:   color.NRGBA{R: 0x6E, G: 0xC9, B: 0x87, A: 0xFF},
	DelLine:     color.NRGBA{R: 0x3A, G: 0x1D, B: 0x1F, A: 0xFF}, // #3A1D1F
	DelWord:     color.NRGBA{R: 0x6E, G: 0x2E, B: 0x33, A: 0xFF}, // #6E2E33
	DelGutter:   color.NRGBA{R: 0x2F, G: 0x17, B: 0x19, A: 0xFF},
	DelMarker:   color.NRGBA{R: 0xE5, G: 0x7E, B: 0x84, A: 0xFF},
	Warning:     color.NRGBA{R: 0xD9, G: 0xA4, B: 0x41, A: 0xFF}, // #D9A441
	WarningSoft: color.NRGBA{R: 0xD9, G: 0xA4, B: 0x41, A: 0x24},
	Danger:      color.NRGBA{R: 0xE5, G: 0x73, B: 0x73, A: 0xFF},
	DangerSoft:  color.NRGBA{R: 0xE5, G: 0x73, B: 0x73, A: 0x24},
	Success:     color.NRGBA{R: 0x6E, G: 0xC9, B: 0x87, A: 0xFF},
	Info:        color.NRGBA{R: 0x7D, G: 0xB3, B: 0xD6, A: 0xFF},
	ScrollBar:   color.NRGBA{R: 0x9C, G: 0x9A, B: 0x94, A: 0x78},
	DimOverlay:  color.NRGBA{R: 0x15, G: 0x15, B: 0x14, A: 0x78},
	TokKeyword:  color.NRGBA{R: 0xE0, G: 0x9A, B: 0x78, A: 0xFF},
	TokString:   color.NRGBA{R: 0xA8, G: 0xCE, B: 0x96, A: 0xFF},
	TokComment:  color.NRGBA{R: 0x82, G: 0x80, B: 0x79, A: 0xFF},
	TokNumber:   color.NRGBA{R: 0xDE, G: 0xB8, B: 0x72, A: 0xFF},
	TokType:     color.NRGBA{R: 0x8C, G: 0xBD, B: 0xDC, A: 0xFF},
	TokFunc:     color.NRGBA{R: 0xCC, G: 0xAB, B: 0xE6, A: 0xFF},
	TokPunct:    color.NRGBA{R: 0xC4, G: 0xC1, B: 0xBA, A: 0xFF},
	TokAttr:     color.NRGBA{R: 0xD9, G: 0xA4, B: 0x41, A: 0xFF},
	Transparent: color.NRGBA{0, 0, 0, 0},
}

// LightPalette provides a calm warm light theme matching the dark theme's hierarchy.
var LightPalette = Palette{
	IsDark:      false,
	BgMain:      color.NRGBA{R: 0xFA, G: 0xF9, B: 0xF6, A: 0xFF},
	BgSidebar:   color.NRGBA{R: 0xF0, G: 0xEE, B: 0xE9, A: 0xFF},
	BgSurface:   color.NRGBA{R: 0xE8, G: 0xE5, B: 0xDF, A: 0xFF},
	BgRaised:    color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF},
	BgHover:     color.NRGBA{R: 0x00, G: 0x00, B: 0x00, A: 0x0C},
	BgSelected:  color.NRGBA{R: 0xB8, G: 0x6B, B: 0x3A, A: 0x26},
	BgHunk:      color.NRGBA{R: 0xEC, G: 0xF0, B: 0xF5, A: 0xFF},
	BgGap:       color.NRGBA{R: 0xF2, G: 0xF1, B: 0xED, A: 0xFF},
	BgBanner:    color.NRGBA{R: 0xF7, G: 0xEE, B: 0xDC, A: 0xFF},
	Border:      color.NRGBA{R: 0xD5, G: 0xD1, B: 0xC8, A: 0xFF},
	Text:        color.NRGBA{R: 0x1F, G: 0x1E, B: 0x1C, A: 0xFF},
	TextMuted:   color.NRGBA{R: 0x66, G: 0x63, B: 0x5C, A: 0xFF},
	TextFaint:   color.NRGBA{R: 0x8A, G: 0x86, B: 0x7D, A: 0xFF},
	OnAccent:    color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF},
	Shadow:      color.NRGBA{R: 0x3C, G: 0x36, B: 0x2C, A: 0x40},
	Scrim:       color.NRGBA{R: 0x3C, G: 0x36, B: 0x2C, A: 0x40},
	BorderSoft:  color.NRGBA{R: 0xE4, G: 0xE1, B: 0xDA, A: 0xFF},
	Accent:      color.NRGBA{R: 0xB3, G: 0x62, B: 0x32, A: 0xFF},
	AccentSoft:  color.NRGBA{R: 0xB3, G: 0x62, B: 0x32, A: 0x1E},
	AddLine:     color.NRGBA{R: 0xE6, G: 0xF5, B: 0xEA, A: 0xFF},
	AddWord:     color.NRGBA{R: 0xB7, G: 0xE5, B: 0xC3, A: 0xFF},
	AddGutter:   color.NRGBA{R: 0xDA, G: 0xEE, B: 0xDF, A: 0xFF},
	AddMarker:   color.NRGBA{R: 0x1B, G: 0x6E, B: 0x35, A: 0xFF},
	DelLine:     color.NRGBA{R: 0xFC, G: 0xEB, B: 0xEC, A: 0xFF},
	DelWord:     color.NRGBA{R: 0xF4, G: 0xC2, B: 0xC5, A: 0xFF},
	DelGutter:   color.NRGBA{R: 0xF6, G: 0xDD, B: 0xDF, A: 0xFF},
	DelMarker:   color.NRGBA{R: 0xA6, G: 0x26, B: 0x2E, A: 0xFF},
	Warning:     color.NRGBA{R: 0x9E, G: 0x6C, B: 0x0D, A: 0xFF},
	WarningSoft: color.NRGBA{R: 0xD9, G: 0xA4, B: 0x41, A: 0x28},
	Danger:      color.NRGBA{R: 0xB3, G: 0x26, B: 0x1E, A: 0xFF},
	DangerSoft:  color.NRGBA{R: 0xB3, G: 0x26, B: 0x1E, A: 0x1A},
	Success:     color.NRGBA{R: 0x1B, G: 0x6E, B: 0x35, A: 0xFF},
	Info:        color.NRGBA{R: 0x21, G: 0x64, B: 0x96, A: 0xFF},
	ScrollBar:   color.NRGBA{R: 0x66, G: 0x63, B: 0x5C, A: 0x66},
	DimOverlay:  color.NRGBA{R: 0xFA, G: 0xF9, B: 0xF6, A: 0x80},
	TokKeyword:  color.NRGBA{R: 0x9D, G: 0x3F, B: 0x22, A: 0xFF},
	TokString:   color.NRGBA{R: 0x2B, G: 0x6B, B: 0x2E, A: 0xFF},
	TokComment:  color.NRGBA{R: 0x7A, G: 0x76, B: 0x6E, A: 0xFF},
	TokNumber:   color.NRGBA{R: 0x8F, G: 0x59, B: 0x02, A: 0xFF},
	TokType:     color.NRGBA{R: 0x1D, G: 0x5B, B: 0x8A, A: 0xFF},
	TokFunc:     color.NRGBA{R: 0x66, G: 0x38, B: 0x91, A: 0xFF},
	TokPunct:    color.NRGBA{R: 0x4A, G: 0x48, B: 0x44, A: 0xFF},
	TokAttr:     color.NRGBA{R: 0x8A, G: 0x5B, B: 0x05, A: 0xFF},
	Transparent: color.NRGBA{0, 0, 0, 0},
}

func paletteForName(name string) Palette {
	if name == "light" {
		return LightPalette
	}
	return DarkPalette
}

// AppTheme maps the palette onto the few stock Fyne widgets the app still uses (text entries).
type AppTheme struct {
	base    fyne.Theme
	palette Palette
}

func newAppTheme(p Palette) fyne.Theme {
	return &AppTheme{base: theme.DefaultTheme(), palette: p}
}

func (t *AppTheme) Color(name fyne.ThemeColorName, _ fyne.ThemeVariant) color.Color {
	p := t.palette
	switch name {
	case theme.ColorNameBackground:
		return p.BgMain
	case theme.ColorNameOverlayBackground, theme.ColorNameMenuBackground:
		return p.BgRaised
	case theme.ColorNameInputBackground:
		return p.BgMain
	case theme.ColorNameButton:
		return p.BgSurface
	case theme.ColorNameInputBorder, theme.ColorNameSeparator:
		return p.Border
	case theme.ColorNameForeground:
		return p.Text
	case theme.ColorNameForegroundOnPrimary:
		return p.OnAccent
	case theme.ColorNamePlaceHolder, theme.ColorNameDisabled:
		return p.TextFaint
	case theme.ColorNamePrimary, theme.ColorNameFocus:
		return p.Accent
	case theme.ColorNameSelection:
		return p.BgSelected
	case theme.ColorNameHover:
		return p.BgHover
	case theme.ColorNameScrollBar:
		return p.ScrollBar
	case theme.ColorNameError:
		return p.Danger
	case theme.ColorNameWarning:
		return p.Warning
	case theme.ColorNameSuccess:
		return p.Success
	}
	variant := theme.VariantDark
	if !p.IsDark {
		variant = theme.VariantLight
	}
	return t.base.Color(name, variant)
}

func (t *AppTheme) Font(style fyne.TextStyle) fyne.Resource {
	switch {
	case style.Symbol:
		return t.base.Font(style)
	case style.Monospace && style.Bold:
		return resMonoBold
	case style.Monospace:
		return resMono
	case style.Bold:
		return resUIBold
	default:
		return resUI
	}
}

func (t *AppTheme) Icon(name fyne.ThemeIconName) fyne.Resource { return t.base.Icon(name) }

func (t *AppTheme) Size(name fyne.ThemeSizeName) float32 {
	switch name {
	case theme.SizeNameText:
		return uiSize
	case theme.SizeNamePadding:
		return 3
	case theme.SizeNameInnerPadding:
		return 7
	case theme.SizeNameInlineIcon:
		return 14
	case theme.SizeNameInputRadius:
		return 7
	case theme.SizeNameSelectionRadius:
		return 4
	}
	return t.base.Size(name)
}
