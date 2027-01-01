package gui

import (
	"testing"

	"github.com/zodiacse7en/slipnet-desktop/internal/engine"
	"github.com/zodiacse7en/slipnet-desktop/internal/logx"
	"github.com/zodiacse7en/slipnet-desktop/internal/model"
)

// newTestApp builds the whole interface on a temporary store.
func newTestApp(t *testing.T) *App {
	t.Helper()
	store, err := model.OpenStore(t.TempDir())
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	bus := logx.NewBus(64)
	e := engine.New(store, bus)
	t.Cleanup(e.Close)
	return New(store, e, bus)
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
