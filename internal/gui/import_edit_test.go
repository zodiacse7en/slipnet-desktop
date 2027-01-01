package gui

import (
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"

	"github.com/zodiacse7en/slipnet-desktop/internal/engine"
	"github.com/zodiacse7en/slipnet-desktop/internal/logx"
	"github.com/zodiacse7en/slipnet-desktop/internal/model"
)

// headlessApp builds the application shell on the test driver, so the dialogs
// can be opened and their buttons tapped without a display.
func headlessApp(t *testing.T) (*App, *model.Store) {
	t.Helper()
	ta := test.NewApp()
	t.Cleanup(ta.Quit)

	store, err := model.OpenStore(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	bus := logx.NewBus(200)
	a := &App{
		fyneApp: ta,
		win:     ta.NewWindow("slipnet-test"),
		store:   store,
		engine:  engine.New(store, bus),
		bus:     bus,
		pages:   map[string]fyne.CanvasObject{},
		nav:     map[string]*widget.Button{},
		pal:     NewPalette(ThemeDark, "blue"),
	}
	a.profiles = newProfilesPage(a)
	return a, store
}

// walkContainers visits every object reachable through containers. Dialog
// buttons live in a grid, so they are found this way; the widgets inside a
// form are not reachable and are not needed.
//
// A scroll is followed as well: the editor keeps its form inside a scroll,
// and without this the form and the fields in it cannot be found at all.
func walkContainers(obj fyne.CanvasObject, fn func(fyne.CanvasObject)) {
	if obj == nil {
		return
	}
	fn(obj)
	switch c := obj.(type) {
	case *fyne.Container:
		for _, child := range c.Objects {
			walkContainers(child, fn)
		}
	case *container.Scroll:
		walkContainers(c.Content, fn)
	}
}

// dialogButtons returns the buttons of the topmost dialog.
func dialogButtons(a *App) []*widget.Button {
	overlays := a.win.Canvas().Overlays().List()
	if len(overlays) == 0 {
		return nil
	}
	popup, ok := overlays[len(overlays)-1].(*widget.PopUp)
	if !ok {
		return nil
	}
	var out []*widget.Button
	walkContainers(popup.Content, func(o fyne.CanvasObject) {
		if b, ok := o.(*widget.Button); ok {
			out = append(out, b)
		}
	})
	return out
}

// tapButton finds a button by its label and taps it.
//
// The callback is invoked directly rather than through test.Tap: a tap needs a
// canvas to find the widget in, and the buttons of a dialog live in an overlay
// that the test driver does not walk. OnTapped is what a tap ends up calling.
func tapButton(t *testing.T, a *App, label string) {
	t.Helper()
	for _, b := range dialogButtons(a) {
		if b.Text == label {
			b.OnTapped()
			return
		}
	}
	t.Fatalf("no %q button in the dialog (have %v)", label, buttonLabels(a))
}

func buttonLabels(a *App) []string {
	var out []string
	for _, b := range dialogButtons(a) {
		out = append(out, b.Text)
	}
	return out
}

// dialogEntry returns the first text entry in the topmost dialog.
func dialogEntry(a *App) *widget.Entry {
	overlays := a.win.Canvas().Overlays().List()
	if len(overlays) == 0 {
		return nil
	}
	popup, ok := overlays[len(overlays)-1].(*widget.PopUp)
	if !ok {
		return nil
	}
	var found *widget.Entry
	walkContainers(popup.Content, func(o fyne.CanvasObject) {
		if found != nil {
			return
		}
		if e, ok := o.(*widget.Entry); ok {
			found = e
		}
	})
	return found
}

// sampleConfig builds the config the Android app exports.
func sampleConfig() *model.Profile {
	p := model.NewProfile(model.TunnelDNSTT)
	p.Name = "Imported config"
	p.Domain = "tunnel.example.com"
	p.DNSTTPublicKey = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	p.Resolvers = []model.Resolver{{Host: "8.8.8.8", Port: 53}}
	return p
}

// TestImportThenEditThenSave walks the path the user reported: import a
// config, open the editor on it, press save. None of it may take the program
// down.
func TestImportThenEditThenSave(t *testing.T) {
	a, store := headlessApp(t)

	// 1. import through the import dialog
	a.importDialog()
	entry := dialogEntry(a)
	if entry == nil {
		t.Fatal("the import dialog has no text field")
	}
	entry.SetText(model.URI(sampleConfig()))
	tapButton(t, a, tr("common.apply"))

	if got := len(store.Profiles()); got != 1 {
		t.Fatalf("import produced %d profiles, want 1", got)
	}

	// 2. open the editor on the imported profile
	imported := store.Profiles()[0]
	a.editProfile(imported)
	if len(dialogButtons(a)) == 0 {
		t.Fatal("the editor did not open")
	}

	// 3. press save
	tapButton(t, a, tr("editor.save"))

	if got := len(store.Profiles()); got != 1 {
		t.Fatalf("saving changed the profile count to %d", got)
	}
}

// TestImportIncompleteConfigThenSave covers an import that does not validate:
// the editor has to reopen with the complaint instead of taking the program
// down, which is the path an imported config with missing fields takes.
func TestImportIncompleteConfigThenSave(t *testing.T) {
	a, store := headlessApp(t)

	p := sampleConfig()
	p.DNSTTPublicKey = "" // the key is often added later
	a.importDialog()
	entry := dialogEntry(a)
	if entry == nil {
		t.Fatal("the import dialog has no text field")
	}
	entry.SetText(model.URI(p))
	tapButton(t, a, tr("common.apply"))

	if got := len(store.Profiles()); got != 1 {
		t.Fatalf("import produced %d profiles, want 1", got)
	}
	a.editProfile(store.Profiles()[0])
	tapButton(t, a, tr("editor.save"))

	// The editor must still be open, showing the complaint.
	if len(dialogButtons(a)) == 0 {
		t.Fatal("the editor did not reopen after the complaint")
	}
}

// TestImportUnsupportedTypeThenSave covers a vless:// import: the tunnel type
// has no engine yet, so saving has to report that rather than crash.
func TestImportUnsupportedTypeThenSave(t *testing.T) {
	a, store := headlessApp(t)

	a.importDialog()
	entry := dialogEntry(a)
	if entry == nil {
		t.Fatal("the import dialog has no text field")
	}
	entry.SetText("vless://11111111-2222-3333-4444-555555555555@vless.example.com:443?encryption=none&security=tls&type=ws&path=/x#Remote")
	tapButton(t, a, tr("common.apply"))

	if got := len(store.Profiles()); got != 1 {
		t.Fatalf("import produced %d profiles, want 1", got)
	}
	a.editProfile(store.Profiles()[0])
	tapButton(t, a, tr("editor.save"))

	if len(dialogButtons(a)) == 0 {
		t.Fatal("the editor did not reopen after the complaint")
	}
}

// TestNewProfileThenEditThenSave is the same walk for a profile created by
// hand, which is the flow that used to work.
func TestNewProfileThenEditThenSave(t *testing.T) {
	a, store := headlessApp(t)

	a.editProfile(nil)
	if len(dialogButtons(a)) == 0 {
		t.Fatal("the editor did not open")
	}
	tapButton(t, a, tr("editor.save"))
	_ = store
}
