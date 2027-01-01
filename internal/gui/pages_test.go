package gui

import (
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"

	"github.com/zodiacse7en/slipnet-desktop/internal/engine"
	"github.com/zodiacse7en/slipnet-desktop/internal/logx"
	"github.com/zodiacse7en/slipnet-desktop/internal/model"
)

// newTestApp builds the whole interface on the headless test driver.
//
// The real driver is deliberately not used here: it opens a window on the
// display, and the test machine has no display to open it on.
func newTestApp(t *testing.T) *App {
	t.Helper()
	ta := test.NewApp()
	t.Cleanup(ta.Quit)

	store, err := model.OpenStore(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	bus := logx.NewBus(64)
	e := engine.New(store, bus)
	t.Cleanup(e.Close)

	a := &App{
		fyneApp: ta,
		win:     ta.NewWindow("slipnet-test"),
		store:   store,
		engine:  e,
		bus:     bus,
		pages:   map[string]fyne.CanvasObject{},
		nav:     map[string]*widget.Button{},
		pal:     NewPalette(ThemeDark, "blue"),
	}
	return a
}

// TestEveryPageComesUp builds the whole interface.
//
// The pages are built before the window is shown, so a page that reads a
// widget its neighbour has not made yet takes the whole application down
// before there is a window to show the complaint in. Every page is built
// here so that failure is caught by the tests instead of by the user.
func TestEveryPageComesUp(t *testing.T) {
	a := newTestApp(t)
	a.build()
	for _, id := range []string{pageHome, pageProfiles, pageScanner, pageLogs, pageSettings} {
		a.showPage(id)
	}
}

// TestTheScannerFilterBarComesUp is the case that broke: the sort and score
// selects were given their values while the table was still being built, and
// the callback they fired read a select that did not exist yet.
//
// The scanner page is built on its own here so the failure points at the
// page rather than at the pages around it.
func TestTheScannerFilterBarComesUp(t *testing.T) {
	a := newTestApp(t)
	a.build()
	page := a.page(pageScanner)
	if page == nil {
		t.Fatal("the scanner page was not built")
	}
	a.showPage(pageScanner)
}
