package gui

import (
	"image/color"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/theme"
)

// Palette holds the SlipNet brand colours taken from the Android theme
// (app.slipnet.presentation.theme.Color) so both clients look alike.
type Palette struct {
	Primary       color.NRGBA
	PrimaryDark   color.NRGBA
	PrimaryLight  color.NRGBA
	Secondary     color.NRGBA
	Connected     color.NRGBA
	Disconnected  color.NRGBA
	Connecting    color.NRGBA
	Warning       color.NRGBA
	Success       color.NRGBA
	Background    color.NRGBA
	Surface       color.NRGBA
	SurfaceRaised color.NRGBA
	Border        color.NRGBA
	Text          color.NRGBA
	TextMuted     color.NRGBA
	Input         color.NRGBA
}

// Accents are the selectable brand colours; "blue" is the app default.
var Accents = map[string]struct {
	Name  string
	Main  color.NRGBA
	Dark  color.NRGBA
	Light color.NRGBA
}{
	"blue":   {Name: "Blue", Main: rgba(0x21, 0x96, 0xF3), Dark: rgba(0x19, 0x76, 0xD2), Light: rgba(0x64, 0xB5, 0xF6)},
	"teal":   {Name: "Teal", Main: rgba(0x03, 0xDA, 0xC6), Dark: rgba(0x00, 0xA8, 0x96), Light: rgba(0x4D, 0xE6, 0xCF)},
	"purple": {Name: "Purple", Main: rgba(0x66, 0x50, 0xA4), Dark: rgba(0x4F, 0x37, 0x8B), Light: rgba(0xD0, 0xBC, 0xFF)},
	"green":  {Name: "Green", Main: rgba(0x4C, 0xAF, 0x50), Dark: rgba(0x38, 0x8E, 0x3C), Light: rgba(0x81, 0xC7, 0x84)},
	"orange": {Name: "Orange", Main: rgba(0xFF, 0x98, 0x00), Dark: rgba(0xF5, 0x7C, 0x00), Light: rgba(0xFF, 0xB7, 0x4D)},
}

func rgba(r, g, b uint8) color.NRGBA { return color.NRGBA{R: r, G: g, B: b, A: 0xff} }
func rgbaA(r, g, b, a uint8) color.NRGBA {
	return color.NRGBA{R: r, G: g, B: b, A: a}
}

// Blend mixes a colour with the background; used for hover and chip fills.
func Blend(c color.NRGBA, alpha uint8) color.NRGBA {
	return color.NRGBA{R: c.R, G: c.G, B: c.B, A: alpha}
}

// ThemeID names a visual mode.
type ThemeID string

// Supported theme modes.
const (
	ThemeSystem ThemeID = "system"
	ThemeDark   ThemeID = "dark"
	ThemeLight  ThemeID = "light"
	ThemeAMOLED ThemeID = "amoled"
)

// NewPalette builds the colour set for a mode and accent.
func NewPalette(mode ThemeID, accent string) Palette {
	a, ok := Accents[accent]
	if !ok {
		a = Accents["blue"]
	}
	p := Palette{
		Primary:      a.Main,
		PrimaryDark:  a.Dark,
		PrimaryLight: a.Light,
		Secondary:    rgba(0x03, 0xDA, 0xC6),
		Connected:    rgba(0x4C, 0xAF, 0x50),
		Disconnected: rgba(0xF4, 0x43, 0x36),
		Connecting:   rgba(0xFF, 0x98, 0x00),
		Warning:      rgba(0xFF, 0xC1, 0x07),
		Success:      rgba(0x4C, 0xAF, 0x50),
	}
	switch mode {
	case ThemeLight:
		p.Background = rgba(0xFF, 0xFB, 0xFE)
		p.Surface = rgba(0xF7, 0xF2, 0xFA)
		p.SurfaceRaised = color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff}
		p.Border = rgba(0xCA, 0xC5, 0xD0)
		p.Text = rgba(0x1C, 0x1B, 0x1F)
		p.TextMuted = rgba(0x5F, 0x5B, 0x66)
		p.Input = rgba(0xF3, 0xED, 0xF7)
	case ThemeAMOLED:
		// Opaque black. A zero-valued NRGBA is transparent rather than black, so
		// the amoled theme rendered a see-through window.
		p.Background = rgba(0x00, 0x00, 0x00)
		p.Surface = rgba(0x0A, 0x0A, 0x0A)
		p.SurfaceRaised = rgba(0x1A, 0x1A, 0x1A)
		p.Border = rgba(0x2A, 0x2A, 0x2A)
		p.Text = rgba(0xEC, 0xEC, 0xEC)
		p.TextMuted = rgba(0x9A, 0x9A, 0x9A)
		p.Input = rgba(0x16, 0x16, 0x16)
	default: // dark and system (the app defaults to its dark palette)
		p.Background = rgba(0x1C, 0x1B, 0x1F)
		p.Surface = rgba(0x25, 0x24, 0x28)
		p.SurfaceRaised = rgba(0x2E, 0x2C, 0x33)
		p.Border = rgba(0x49, 0x45, 0x51)
		p.Text = rgba(0xE6, 0xE1, 0xE6)
		p.TextMuted = rgba(0xA8, 0xA2, 0xAE)
		p.Input = rgba(0x2A, 0x29, 0x2E)
	}
	return p
}

// slipTheme adapts a palette to the fyne.Theme contract. Anything the palette
// does not define falls through to the built-in theme, so icons and fonts keep
// working without shipping extra assets.
type slipTheme struct {
	base fyne.Theme
	pal  Palette
	dark bool
}

func newTheme(app fyne.App, mode ThemeID, accent string) fyne.Theme {
	var base fyne.Theme
	dark := true
	switch mode {
	case ThemeLight:
		base, dark = theme.LightTheme(), false
	case ThemeSystem:
		base = theme.DefaultTheme()
		if app != nil && app.Settings() != nil {
			dark = app.Settings().ThemeVariant() != theme.VariantLight
		}
	default:
		base = theme.DarkTheme()
	}
	return &slipTheme{base: base, pal: NewPalette(mode, accent), dark: dark}
}

// Color returns the palette value for known names and delegates the rest.
func (t *slipTheme) Color(name fyne.ThemeColorName, variant fyne.ThemeVariant) color.Color {
	switch name {
	case theme.ColorNameBackground:
		return t.pal.Background
	case theme.ColorNameButton:
		return t.pal.SurfaceRaised
	case theme.ColorNamePrimary:
		return t.pal.Primary
	case theme.ColorNameForeground:
		return t.pal.Text
	case theme.ColorNameInputBackground:
		return t.pal.Input
	case theme.ColorNameInputBorder:
		return t.pal.Border
	case theme.ColorNamePlaceHolder:
		return t.pal.TextMuted
	case theme.ColorNameSeparator:
		return t.pal.Border
	case theme.ColorNameMenuBackground:
		return t.pal.SurfaceRaised
	case theme.ColorNameOverlayBackground:
		return t.pal.SurfaceRaised
	case theme.ColorNameHeaderBackground:
		return t.pal.Surface
	case theme.ColorNameHover:
		return Blend(t.pal.Primary, 0x22)
	case theme.ColorNameSelection:
		return Blend(t.pal.Primary, 0x44)
	case theme.ColorNameFocus:
		return Blend(t.pal.Primary, 0x66)
	case theme.ColorNameDisabled:
		return t.pal.TextMuted
	case theme.ColorNameDisabledButton:
		return t.pal.Surface
	case theme.ColorNameError:
		return t.pal.Disconnected
	case theme.ColorNameWarning:
		return t.pal.Warning
	case theme.ColorNameSuccess:
		return t.pal.Success
	}
	return t.base.Color(name, variant)
}

// Font delegates to the built-in theme.
func (t *slipTheme) Font(style fyne.TextStyle) fyne.Resource { return t.base.Font(style) }

// Icon delegates to the built-in theme.
func (t *slipTheme) Icon(name fyne.ThemeIconName) fyne.Resource { return t.base.Icon(name) }

// Size delegates, nudging the base text size up for readability on desktop.
func (t *slipTheme) Size(name fyne.ThemeSizeName) float32 {
	if name == theme.SizeNameText {
		return 14
	}
	return t.base.Size(name)
}
