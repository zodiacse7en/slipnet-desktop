// Package gui is the Fyne interface: a sidebar shell with the Home, Profiles,
// Scanner, Logs and Settings pages, driven by the engine and the profile store.
package gui

import (
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/app"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/zodiacse7en/slipnet-desktop/internal/engine"
	"github.com/zodiacse7en/slipnet-desktop/internal/logx"
	"github.com/zodiacse7en/slipnet-desktop/internal/model"
)

// Version is stamped by the linker at build time (-X internal/gui.Version=...).
var Version = "dev"

// Page identifiers used by the sidebar.
const (
	pageHome     = "home"
	pageProfiles = "profiles"
	pageScanner  = "scanner"
	pageLogs     = "logs"
	pageSettings = "settings"
)

// App owns the window, the page stack and the background pumps that move data
// from the engine into widgets.
type App struct {
	fyneApp fyne.App
	win     fyne.Window

	store  *model.Store
	engine *engine.Engine
	bus    *logx.Bus

	mu       sync.RWMutex
	pal      Palette
	themeID  string
	accent   string
	lang     string
	status   engine.Status
	current  string
	quitting   bool
	rebuilding atomic.Bool

	stack  *fyne.Container
	pages  map[string]fyne.CanvasObject
	nav    map[string]*widget.Button
	root   *fyne.Container
	statusText *canvas.Text
	statusDot  *canvas.Circle

	home     *homePage
	profiles *profilesPage
	scanner  *scannerPage
	logs     *logsPage
	settings *settingsPage

	quitCh   chan struct{}
	quitOnce sync.Once

	// trayOK records that a system tray entry really exists. Hiding the window
	// is only safe when there is a tray icon to bring it back; otherwise closing
	// the window has to quit, or the process is left running with no way to
	// reach it.
	trayOK    bool
	startPage string
}

// New constructs the application shell. Nothing is shown until Run.
func New(store *model.Store, e *engine.Engine, bus *logx.Bus) *App {
	s := store.Settings()
	i18n.setLang(s.Language)
	a := &App{
		store:   store,
		engine:  e,
		bus:     bus,
		pages:   map[string]fyne.CanvasObject{},
		nav:     map[string]*widget.Button{},
		themeID: s.Theme,
		accent:  s.Accent,
		lang:    s.Language,
		status:  e.Status(),
	}
	a.pal = NewPalette(ThemeID(a.themeID), a.accent)
	a.fyneApp = app.NewWithID("app.slipnet.desktop")
	a.fyneApp.Settings().SetTheme(newTheme(a.fyneApp, ThemeID(a.themeID), a.accent))
	a.win = a.fyneApp.NewWindow(fmt.Sprintf("%s %s — %s", tr("app.title"), tr("app.subtitle"), Version))
	a.win.SetIcon(iconResource())

	w, h := s.WindowSize[0], s.WindowSize[1]
	if w < 900 || h < 600 {
		w, h = 1120, 780
	}
	a.win.Resize(fyne.NewSize(float32(w), float32(h)))
	return a
}

// SetStartPage chooses the page shown at startup. It is mostly there for
// screenshots and for a desktop shortcut that opens the scanner directly.
func (a *App) SetStartPage(id string) { a.startPage = id }

// Window exposes the fyne window to dialogs.
func (a *App) Window() fyne.Window { return a.win }

// palette copies the current colour set (safe from any goroutine).
func (a *App) palette() Palette {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.pal
}

// build assembles the sidebar plus the page stack. It is called once at startup
// and again whenever the theme or language changes, so the whole window is
// rebuilt from the current preferences.
func (a *App) build() {
	pal := a.palette()
	a.nav = map[string]*widget.Button{}
	a.pages = map[string]fyne.CanvasObject{}
	a.stack = container.NewStack()
	for _, id := range []string{pageHome, pageProfiles, pageScanner, pageLogs, pageSettings} {
		a.pages[id] = a.page(id)
		a.stack.Add(a.pages[id])
	}

	title := canvas.NewText(tr("app.title"), pal.Primary)
	title.TextSize = 21
	title.TextStyle = fyne.TextStyle{Bold: true}
	sub := canvas.NewText(tr("app.subtitle") + " " + Version, pal.TextMuted)
	sub.TextSize = 11
	brand := container.NewVBox(title, sub)

	navBox := container.NewVBox()
	items := []struct {
		id   string
		icon fyne.Resource
		text string
	}{
		{pageHome, theme.HomeIcon(), tr("nav.home")},
		{pageProfiles, theme.ListIcon(), tr("nav.profiles")},
		{pageScanner, theme.SearchIcon(), tr("nav.scanner")},
		{pageLogs, theme.FileTextIcon(), tr("nav.logs")},
		{pageSettings, theme.SettingsIcon(), tr("nav.settings")},
	}
	for _, item := range items {
		btn := widget.NewButtonWithIcon("  "+item.text, item.icon, nil)
		btn.Alignment = widget.ButtonAlignLeading
		id := item.id
		btn.OnTapped = func() { a.showPage(id) }
		a.nav[id] = btn
		navBox.Add(btn)
	}

	a.statusText = canvas.NewText(tr("home.idle"), pal.TextMuted)
	a.statusText.TextSize = 12
	a.statusDot = canvas.NewCircle(pal.TextMuted)
	a.statusDot.Resize(fyne.NewSize(10, 10))
	statusRow := container.NewBorder(nil, nil, a.statusDot, nil,
		container.NewPadded(a.statusText))

	sidebarBody := container.NewBorder(nil, container.NewVBox(
		widget.NewSeparator(),
		container.NewPadded(statusRow),
	), nil, nil, container.NewVBox(brand, container.NewPadded(navBox)))

	side := container.NewPadded(sidebarBody)
	// The sidebar keeps a constant width while the page stack takes the rest.
	a.root = container.NewBorder(nil, nil, fixedWidth(side, 240), nil, container.NewPadded(a.stack))
	a.win.SetContent(a.root)
	a.showPage(pageHome)
	a.buildMenu()
	a.installTray()
}

// fixedWidth keeps an object at a constant width while it follows the available
// height. A layout is required because the built-in layouts either stretch
// (Border, Center) or wrap (GridWrap) their children.
func fixedWidth(o fyne.CanvasObject, w float32) *fyne.Container {
	return container.New(fixedWidthLayout{w}, o)
}

// fixedWidthLayout is a single-column layout with a pinned width.
type fixedWidthLayout struct{ width float32 }

func (f fixedWidthLayout) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	for _, o := range objects {
		o.Move(fyne.NewPos(0, 0))
		o.Resize(fyne.NewSize(f.width, size.Height))
	}
}

func (f fixedWidthLayout) MinSize(objects []fyne.CanvasObject) fyne.Size {
	h := float32(0)
	for _, o := range objects {
		if m := o.MinSize().Height; m > h {
			h = m
		}
	}
	return fyne.NewSize(f.width, h)
}

// page constructs a page controller.
func (a *App) page(id string) fyne.CanvasObject {
	switch id {
	case pageHome:
		a.home = newHomePage(a)
		return a.home.container()
	case pageProfiles:
		a.profiles = newProfilesPage(a)
		return a.profiles.container()
	case pageScanner:
		a.scanner = newScannerPage(a)
		return a.scanner.container()
	case pageLogs:
		a.logs = newLogsPage(a)
		return a.logs.container()
	case pageSettings:
		a.settings = newSettingsPage(a)
		return a.settings.container()
	}
	return container.NewVBox()
}

// showPage raises one page and highlights its nav button.
func (a *App) showPage(id string) {
	if a.stack == nil {
		return
	}
	c, ok := a.pages[id]
	if !ok {
		return
	}
	a.mu.Lock()
	a.current = id
	a.mu.Unlock()

	a.stack.Objects = []fyne.CanvasObject{c}
	a.stack.Refresh()
	for navID, btn := range a.nav {
		if navID == id {
			btn.Importance = widget.HighImportance
		} else {
			btn.Importance = widget.MediumImportance
		}
		btn.Refresh()
	}
	switch id {
	case pageProfiles:
		a.profiles.reload()
	case pageLogs:
		a.logs.reload()
	case pageHome:
		a.home.update(a.currentStatus())
	}
	a.root.Refresh()
}

// currentPage is the visible page id.
func (a *App) currentPage() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.current
}

// currentStatus copies the last status snapshot.
func (a *App) currentStatus() engine.Status {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.status
}

// pumpStatus subscribes to the engine and repaints the status areas.
func (a *App) pumpStatus() {
	ch, cancel := a.engine.Subscribe()
	defer cancel()
	for st := range ch {
		s := st
		fyne.Do(func() {
			a.mu.Lock()
			a.status = s
			a.mu.Unlock()
			if a.home != nil {
				a.home.update(s)
			}
			a.updateSidebarStatus(s)
			if a.profiles != nil {
				a.profiles.updateActive(s)
			}
		})
	}
}

func (a *App) updateSidebarStatus(s engine.Status) {
	if a.statusText == nil {
		return
	}
	pal := a.palette()
	label := tr("home.idle")
	switch s.State {
	case engine.StateConnected:
		label = "SOCKS5 " + s.ProxyAddr
		if s.HTTPAddr != "" {
			label += " · HTTP " + s.HTTPAddr
		}
	case engine.StateConnecting:
		label = tr("home.connect") + "…"
	case engine.StateReconnecting:
		label = tr("home.reconnecting")
	case engine.StateError:
		label = tr("home.error")
	}
	a.statusText.Text = truncate(label, 40)
	a.statusText.Color = pal.Text
	a.statusText.Refresh()
	c := stateColor(pal, s.State)
	a.statusDot.FillColor = c
	a.statusDot.Refresh()
}

// pumpLogs appends bus entries to the log page in small batches.
func (a *App) pumpLogs() {
	ch, cancel := a.bus.Subscribe()
	defer cancel()
	var pending []logx.Entry
	tick := time.NewTicker(300 * time.Millisecond)
	defer tick.Stop()
	flush := func() {
		if len(pending) == 0 {
			return
		}
		batch := pending
		pending = nil
		fyne.Do(func() {
			if a.logs != nil {
				a.logs.append(batch)
			}
		})
	}
	for {
		select {
		case e, ok := <-ch:
			if !ok {
				flush()
				return
			}
			pending = append(pending, e)
			if len(pending) >= 128 {
				flush()
			}
		case <-tick.C:
			flush()
		case <-a.done():
			flush()
			return
		}
	}
}

func (a *App) done() <-chan struct{} { return a.quitCh }

// buildMenu installs the window menu bar.
func (a *App) buildMenu() {
	a.win.SetMainMenu(fyne.NewMainMenu(
		fyne.NewMenu(tr("nav.profiles"),
			fyne.NewMenuItem(tr("profiles.add"), func() { a.editProfile(nil) }),
			fyne.NewMenuItem(tr("profiles.import"), func() { a.importDialog() }),
			fyne.NewMenuItem(tr("profiles.export"), func() { a.exportDialog() }),
			fyne.NewMenuItem(tr("home.diagnostics"), func() { a.saveDiagnostics() }),
			fyne.NewMenuItemSeparator(),
			// forceQuit, not Quit: Quit alone shuts the engine down and leaves
			// the window and its event loop running, which is why the menu item
			// looked dead.
			fyne.NewMenuItem(tr("common.quit"), func() { a.requestQuit() }),
		),
		fyne.NewMenu(tr("home.state"),
			fyne.NewMenuItem(tr("home.connect"), func() { a.connectActive() }),
			fyne.NewMenuItem(tr("home.disconnect"), func() { a.disconnect() }),
			fyne.NewMenuItem(tr("home.retry"), func() { a.retryActive() }),
		),
		fyne.NewMenu(tr("nav.home"),
			fyne.NewMenuItem(tr("nav.home"), func() { a.showPage(pageHome) }),
			fyne.NewMenuItem(tr("nav.scanner"), func() { a.showPage(pageScanner) }),
			fyne.NewMenuItem(tr("nav.logs"), func() { a.showPage(pageLogs) }),
			fyne.NewMenuItem(tr("nav.settings"), func() { a.showPage(pageSettings) }),
		),
		fyne.NewMenu(tr("nav.about"),
			fyne.NewMenuItem(tr("about.title"), func() { a.aboutDialog() }),
		),
	))
}

// installTray adds a system tray entry on desktop drivers that support it.
func (a *App) installTray() {
	da, ok := a.fyneApp.(desktop.App)
	if !ok {
		return
	}
	da.SetSystemTrayIcon(iconResource())
	da.SetSystemTrayMenu(a.trayMenu())
	a.trayOK = true
}

// trayMenu is the menu attached to the system tray icon.
func (a *App) trayMenu() *fyne.Menu {
	m := fyne.NewMenu(tr("app.title"),
		fyne.NewMenuItem(tr("home.connect"), func() { a.connectActive() }),
		fyne.NewMenuItem(tr("home.disconnect"), func() { a.disconnect() }),
		fyne.NewMenuItem(tr("nav.home"), func() { a.win.Show(); a.win.RequestFocus() }),
		fyne.NewMenuItemSeparator(),
		fyne.NewMenuItem(tr("common.quit"), func() { a.forceQuit() }),
	)
	return m
}

// Run builds the UI, starts the pumps and blocks until the window closes.
func (a *App) Run() {
	a.quitCh = make(chan struct{})
	a.build()
	if a.startPage != "" {
		a.showPage(a.startPage)
	}
	go a.pumpStatus()
	go a.pumpLogs()

	s := a.store.Settings()
	if s.DebugLog {
		a.bus.SetMinLevel(logx.LevelDebug)
	} else {
		a.bus.SetMinLevel(logx.LevelInfo)
	}
	a.bus.Logf(logx.LevelInfo, "ui", "SlipNet Desktop %s started", Version)
	if s.AutoConnect != "" {
		go func() {
			time.Sleep(1500 * time.Millisecond)
			a.connectID(s.AutoConnect)
		}()
	}
	if s.StartMinimized {
		a.win.Hide()
	}
	a.win.SetOnClosed(func() {
		if a.store.Settings().MinimizeToTray && a.trayOK && !a.quitting {
			// The tray keeps the app alive; hide instead of quitting so an
			// accidental window close does not drop the tunnel.
			a.bus.Logf(logx.LevelInfo, "ui", "window hidden — the session keeps running")
			a.win.Hide()
			return
		}
		a.forceQuit()
	})
	a.win.ShowAndRun()
}

// requestQuit is the Quit menu action. It asks for confirmation first, because
// quitting drops a tunnel the user may be routing traffic through.
func (a *App) requestQuit() {
	if !a.store.Settings().MinimizeToTray {
		a.forceQuit()
		return
	}
	dialog.ShowConfirm(tr("common.quit_confirm_title"), tr("common.quit_confirm"), func(ok bool) {
		if ok {
			a.forceQuit()
			return
		}
		// Keep running, but out of the way: the tray keeps a way back.
		a.win.Hide()
	}, a.win)
}

// forceQuit stops everything and exits the event loop.
func (a *App) forceQuit() {
	a.quitting = true
	a.Quit()
	a.fyneApp.Quit()
}

// Quit persists the window geometry and shuts the engine down.
func (a *App) Quit() {
	a.quitOnce.Do(func() {
		s := a.store.Settings()
		w := a.win.Canvas().Size()
		if w.Width > 0 {
			s.WindowSize = [2]int{int(w.Width), int(w.Height)}
		}
		a.store.SetSettings(s)
		_ = a.store.Flush()
		a.engine.Close()
		close(a.quitCh)
	})
}

// errorDialog reports a failure with its full text.
func (a *App) errorDialog(err error) {
	if err == nil {
		return
	}
	a.bus.Logf(logx.LevelError, "ui", "%v", err)
	dialog.ShowError(err, a.win)
}

// infoDialog shows a modal message.
func (a *App) infoDialog(title, msg string) {
	dialog.ShowInformation(title, msg, a.win)
}

// confirmDialog asks for a yes/no decision.
func (a *App) confirmDialog(title, msg string, onOK func()) {
	dialog.ShowConfirm(title, msg, func(ok bool) {
		if ok && onOK != nil {
			onOK()
		}
	}, a.win)
}

// applyTheme re-reads the visual preferences and rebuilds the interface.
//
// Rebuilding constructs every page again, so it must never be entered twice: a
// widget callback that fires while a page is being built (Select.SetSelected
// triggers OnChanged) would otherwise recurse and burn CPU and memory with no
// window ever appearing.
func (a *App) applyTheme(mode, accent, lang string) {
	if a.rebuilding.Swap(true) {
		return
	}
	defer a.rebuilding.Store(false)

	i18n.setLang(lang)
	a.mu.Lock()
	a.themeID = mode
	a.accent = accent
	a.lang = lang
	a.pal = NewPalette(ThemeID(mode), accent)
	a.mu.Unlock()
	a.fyneApp.Settings().SetTheme(newTheme(a.fyneApp, ThemeID(mode), accent))

	// Rebuild every page so the new colours and strings are picked up, then
	// restore the page the user was looking at.
	current := a.currentPage()
	a.build()
	if current == "" {
		current = pageHome
	}
	a.showPage(current)
}

// connectActive connects the profile selected in the store.
func (a *App) connectActive() {
	id := a.store.ActiveID()
	if id == "" {
		if ps := a.store.Profiles(); len(ps) > 0 {
			id = ps[0].ID
			a.store.SetActive(id)
		}
	}
	if id == "" {
		a.infoDialog(tr("nav.profiles"), tr("profiles.empty"))
		a.showPage(pageProfiles)
		return
	}
	a.connectID(id)
}

// connectID asks the engine to connect a specific profile.
func (a *App) connectID(id string) {
	if err := a.engine.Connect(id); err != nil {
		a.errorDialog(err)
		return
	}
	a.showPage(pageHome)
}

// retryActive restarts the tunnel that is running, or connects the selected
// profile when nothing is running.
//
// It must not call connectActive() after engine.Retry(): the engine is still
// busy with the session it is rebuilding, so a second connect would be
// refused with "a tunnel is already running" and "Retry now" would fail
// while it is working.
func (a *App) retryActive() {
	switch a.currentStatus().State {
	case engine.StateConnected, engine.StateConnecting, engine.StateReconnecting:
		a.engine.Retry()
	default:
		a.connectActive()
	}
}

// disconnect stops the current session.
func (a *App) disconnect() { a.engine.Disconnect() }

// activeProfile resolves the profile the status refers to.
func (a *App) activeProfile() *model.Profile {
	s := a.currentStatus()
	if s.ProfileID != "" {
		if p, err := a.store.Profile(s.ProfileID); err == nil {
			return p
		}
	}
	return a.store.ActiveProfile()
}

// profileLabel renders "name · tunnel" for titles.
func profileLabel(p *model.Profile) string {
	if p == nil {
		return tr("home.no_profile")
	}
	return fmt.Sprintf("%s · %s", p.Name, p.Meta().Name)
}

// clipboardCopy writes text to the system clipboard.
func (a *App) clipboardCopy(text string) {
	cl := a.fyneApp.Clipboard()
	if cl == nil {
		a.infoDialog(tr("common.copy"), text)
		return
	}
	cl.SetContent(text)
	a.bus.Logf(logx.LevelInfo, "ui", "copied to clipboard: %s", truncate(strings.ReplaceAll(text, "\n", " "), 60))
}
