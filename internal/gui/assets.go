package gui

import (
	_ "embed"

	"fyne.io/fyne/v2"
)

// iconPNG is the application mark: concentric rings for the DNS packets that
// carry the tunnel, on the dark surface used by the theme.
//
//go:embed icon.png
var iconPNG []byte

var iconRes fyne.Resource

// iconResource returns the window and tray icon, built once.
func iconResource() fyne.Resource {
	if iconRes == nil {
		iconRes = fyne.NewStaticResource("icon.png", iconPNG)
	}
	return iconRes
}
