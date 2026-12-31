package gui

import (
	"strings"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/widget"

	"github.com/zodiacse7en/slipnet-desktop/internal/model"
)

// walkPanel visits everything inside a card. The card itself is a widget, so
// the plain container walk stops at its edge.
func walkPanel(obj fyne.CanvasObject, fn func(fyne.CanvasObject)) {
	if p, ok := obj.(*panel); ok {
		walkContainers(p.body, fn)
		return
	}
	walkContainers(obj, fn)
}

// countButtons returns how many buttons live under an object.
func countButtons(obj fyne.CanvasObject) int {
	n := 0
	walkPanel(obj, func(o fyne.CanvasObject) {
		if _, ok := o.(*widget.Button); ok {
			n++
		}
	})
	return n
}

// TestProfileCardIsCompact covers the complaint that every profile took up
// the whole screen. The card is two lines of text with a row of icons, so it
// has to stay far below the height of the old three lines plus a footer plus
// five stacked buttons.
func TestProfileCardIsCompact(t *testing.T) {
	a, store := headlessApp(t)
	p := model.NewProfile(model.TunnelDNSTT)
	p.Name = "A profile"
	p.Domain = "t.example.org"
	p.Resolvers = []model.Resolver{{Host: "8.8.8.8", Port: 53}}
	if err := store.SaveProfile(p); err != nil {
		t.Fatalf("save profile: %v", err)
	}

	card := a.profiles.card(p)
	h := card.MinSize().Height
	if h > 110 {
		t.Errorf("the profile card is %.0f pixels tall; it has to fit several on the screen", h)
	}
	if w := card.MinSize().Width; w < 120 {
		t.Errorf("the profile card is only %.0f pixels wide", w)
	}
	if n := countButtons(card); n != 5 {
		t.Errorf("the card carries %d buttons, want 5", n)
	}
}

// TestProfileCardKeepsTheActionsInOneRow covers the other half of the layout
// complaint: five stacked buttons made the list mostly buttons.
func TestProfileCardKeepsTheActionsInOneRow(t *testing.T) {
	a, _ := headlessApp(t)
	p := model.NewProfile(model.TunnelDNSTT)
	p.Name = "A profile"

	card := a.profiles.card(p)
	row := 0
	walkPanel(card, func(o fyne.CanvasObject) {
		c, ok := o.(*fyne.Container)
		if !ok || len(c.Objects) != 5 {
			return
		}
		for _, child := range c.Objects {
			if _, ok := child.(*fyne.Container); !ok {
				return
			}
		}
		row = len(c.Objects)
	})
	if row != 5 {
		t.Errorf("the actions are not in one row of five (found %d)", row)
	}
}

// TestProfileMenuHasTheUsualActions covers the "..." menu: it must offer the
// share code, the copy, the duplicate, the pin and the delete, and the share
// code has to open a dialog with a QR code in it.
func TestProfileMenuHasTheUsualActions(t *testing.T) {
	a, _ := headlessApp(t)
	p := model.NewProfile(model.TunnelDNSTT)
	p.Name = "A profile"
	p.Domain = "t.example.org"

	a.profiles.menu(p)
	labels := buttonLabels(a)
	if len(labels) == 0 {
		t.Fatal("the menu did not open")
	}
	for _, want := range []string{tr("profiles.qr"), tr("common.copy"), tr("profiles.duplicate"), tr("profiles.delete")} {
		found := false
		for _, got := range labels {
			if got == want {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("the menu has no %q action (has %v)", want, labels)
		}
	}

	// The share action has to open the QR dialog, not just close the menu.
	tapButton(t, a, tr("profiles.qr"))
	if len(dialogButtons(a)) == 0 {
		t.Fatal("the QR action did not open a dialog")
	}
	img := findImage(a)
	if img == nil {
		t.Fatal("the QR dialog has no picture in it")
	}
	if m := img.MinSize(); m.Width < 200 || m.Height < 200 {
		t.Errorf("the QR code is %v; it has to be big enough to scan", m)
	}
	if m := img.MinSize(); m.Width != m.Height {
		t.Errorf("the QR code is %v; it has to be square", m)
	}
}

// findImage returns the first picture in the topmost dialog.
func findImage(a *App) *canvas.Image {
	overlays := a.win.Canvas().Overlays().List()
	if len(overlays) == 0 {
		return nil
	}
	popup, ok := overlays[len(overlays)-1].(*widget.PopUp)
	if !ok {
		return nil
	}
	var found *canvas.Image
	walkContainers(popup.Content, func(o fyne.CanvasObject) {
		if found != nil {
			return
		}
		if img, ok := o.(*canvas.Image); ok {
			found = img
		}
	})
	return found
}

// TestQRCodeHasAMarginAndModules covers the two things that made the old QR
// code unscannable: the picture was squeezed into a single pixel by the
// layout, and the code had no white margin around it.
func TestQRCodeHasAMarginAndModules(t *testing.T) {
	img, err := qrImage("slipnet://aGVsbG8gd29ybGQsIHRoaXMgaXMgYSB0ZXN0", 320)
	if err != nil {
		t.Fatalf("qrImage: %v", err)
	}
	if m := img.MinSize(); m.Width < 200 || m.Height < 200 {
		t.Fatalf("the QR code is %v; the layout squeezes an image that does not state its size", m)
	}
	if img.Image == nil {
		t.Fatal("the QR code carries no picture")
	}
	w := int(img.MinSize().Width)
	h := int(img.MinSize().Height)
	if w != h {
		t.Errorf("the QR code is %dx%d; it has to be square", w, h)
	}
	// The margin: the four corners are white, because a scanner needs the
	// quiet zone to find the code.
	for _, corner := range [][2]int{{0, 0}, {w - 1, 0}, {0, h - 1}, {w - 1, h - 1}} {
		r, g, b, _ := img.Image.At(corner[0], corner[1]).RGBA()
		if r < 0x8000 || g < 0x8000 || b < 0x8000 {
			t.Errorf("the corner %v is not white; the code needs a margin", corner)
		}
	}
	// And there are dark modules in the middle.
	dark := 0
	for y := h / 4; y < 3*h/4; y++ {
		for x := w / 4; x < 3*w/4; x++ {
			r, g, b, _ := img.Image.At(x, y).RGBA()
			if r < 0x8000 && g < 0x8000 && b < 0x8000 {
				dark++
			}
		}
	}
	if dark == 0 {
		t.Error("the QR code has no dark modules; it is blank")
	}
}

// TestTheResolverBoxHasNoEmptyTail is the ":53:0" the user kept finding in
// the saved resolvers.
func TestTheResolverBoxHasNoEmptyTail(t *testing.T) {
	p := model.NewProfile(model.TunnelDNSTT)
	p.Resolvers = []model.Resolver{
		{Host: "8.8.8.8", Port: 53},
		{Host: "1.1.1.1", Port: 5353},
	}
	text := model.DisplayResolvers(p.Resolvers)
	if strings.Contains(text, ":53:0") {
		t.Errorf("the resolver text still carries the tail: %q", text)
	}
	if text != "8.8.8.8,1.1.1.1:5353" {
		t.Errorf("the resolver text = %q", text)
	}
}

// TestTheMenuButtonsAreLabelled makes sure the menu rows carry their name:
// the icon alone tells the user nothing.
func TestTheMenuButtonsAreLabelled(t *testing.T) {
	a, _ := headlessApp(t)
	p := model.NewProfile(model.TunnelDNSTT)
	p.Name = "A profile"

	a.profiles.menu(p)
	overlays := a.win.Canvas().Overlays().List()
	if len(overlays) == 0 {
		t.Fatal("the menu did not open")
	}
	popup, ok := overlays[len(overlays)-1].(*widget.PopUp)
	if !ok {
		t.Fatal("the menu is not a popup")
	}
	var rows []*widget.Button
	walkContainers(popup.Content, func(o fyne.CanvasObject) {
		if b, ok := o.(*widget.Button); ok {
			rows = append(rows, b)
		}
	})
	if len(rows) < 4 {
		t.Fatalf("the menu has %d rows", len(rows))
	}
	for _, b := range rows {
		if b.Text == "" {
			t.Error("a menu row has no label")
		}
	}
}

// TestTheProfileCardShowsTheName keeps the card readable after the footer
// was dropped.
func TestTheProfileCardShowsTheName(t *testing.T) {
	a, _ := headlessApp(t)
	p := model.NewProfile(model.TunnelDNSTT)
	p.Name = "A profile"

	card := a.profiles.card(p)
	found := false
	walkPanel(card, func(o fyne.CanvasObject) {
		if txt, ok := o.(*canvas.Text); ok && strings.Contains(txt.Text, p.Name) {
			found = true
		}
	})
	if !found {
		t.Error("the card does not show the name of the profile")
	}
}
