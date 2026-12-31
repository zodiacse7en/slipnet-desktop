package gui

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/zodiacse7en/slipnet-desktop/internal/logx"
	"github.com/zodiacse7en/slipnet-desktop/internal/model"
)

// settingsPage edits the application preferences. Changes are stored as soon as
// a widget commits, which matches the Android settings screen.
type settingsPage struct {
	app *App
	pal Palette

	root fyne.CanvasObject
}

func newSettingsPage(a *App) *settingsPage {
	pal := a.palette()
	s := &settingsPage{app: a, pal: pal}
	st := a.store.Settings()

	save := func(v model.Settings) {
		a.store.SetSettings(v)
		a.engine.SetSettings(v)
		a.applyTheme(v.Theme, v.Accent, v.Language)
		a.bus.SetMinLevel(levelFor(v.DebugLog))
		a.bus.Logf(logx.LevelInfo, "ui", "settings saved")
	}
	mutate := func(fn func(*model.Settings)) {
		cur := a.store.Settings()
		fn(&cur)
		save(cur)
	}

	// OnChanged is wired *after* the initial SetSelected: Fyne fires the callback
	// from SetSelected, and the callback rebuilds the interface — wiring it first
	// would recurse until the process runs out of memory.
	themeSel := widget.NewSelect([]string{"system", "dark", "light", "amoled"}, nil)
	themeSel.SetSelected(st.Theme)
	themeSel.OnChanged = func(v string) {
		mutate(func(x *model.Settings) { x.Theme = v })
	}

	accentNames := make([]string, 0, len(Accents))
	for _, k := range []string{"blue", "teal", "purple", "green", "orange"} {
		accentNames = append(accentNames, Accents[k].Name)
	}
	accentSel := widget.NewSelect(accentNames, nil)
	accentSel.SetSelected(accentName(st.Accent))
	accentSel.OnChanged = func(v string) {
		mutate(func(x *model.Settings) { x.Accent = accentIDFromName(v) })
	}

	langSel := widget.NewSelect([]string{"en", "fa"}, nil)
	langSel.SetSelected(st.Language)
	langSel.OnChanged = func(v string) {
		mutate(func(x *model.Settings) { x.Language = v })
	}

	hostEntry := widget.NewEntry()
	hostEntry.SetText(st.ProxyHost)
	hostEntry.OnChanged = func(v string) {
		mutate(func(x *model.Settings) { x.ProxyHost = strings.TrimSpace(v) })
	}
	portEntry := widget.NewEntry()
	portEntry.SetText(strconv.Itoa(st.ProxyPort))
	portEntry.OnChanged = func(v string) {
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil {
			return
		}
		mutate(func(x *model.Settings) { x.ProxyPort = n })
	}
	httpCheck := widget.NewCheck("", nil)
	httpCheck.Checked = st.HTTPProxy
	httpCheck.OnChanged = func(on bool) {
		mutate(func(x *model.Settings) { x.HTTPProxy = on })
	}
	httpPort := widget.NewEntry()
	httpPort.SetText(strconv.Itoa(st.HTTPPort))
	httpPort.SetPlaceHolder("0 = SOCKS5 port + 1")
	httpPort.OnChanged = func(v string) {
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil {
			return
		}
		mutate(func(x *model.Settings) { x.HTTPPort = n })
	}
	udpCheck := widget.NewCheck("", nil)
	udpCheck.Checked = st.AllowUDP
	udpCheck.OnChanged = func(on bool) {
		mutate(func(x *model.Settings) { x.AllowUDP = on })
	}
	debugCheck := widget.NewCheck("", nil)
	debugCheck.Checked = st.DebugLog
	debugCheck.OnChanged = func(on bool) {
		mutate(func(x *model.Settings) { x.DebugLog = on })
	}
	minCheck := widget.NewCheck("", nil)
	minCheck.Checked = st.StartMinimized
	minCheck.OnChanged = func(on bool) {
		mutate(func(x *model.Settings) { x.StartMinimized = on })
	}
	wakeCheck := widget.NewCheck("", nil)
	wakeCheck.Checked = st.KeepAwake
	wakeCheck.OnChanged = func(on bool) {
		mutate(func(x *model.Settings) { x.KeepAwake = on })
	}
	trayCheck := widget.NewCheck("", nil)
	trayCheck.Checked = st.MinimizeToTray
	trayCheck.OnChanged = func(on bool) {
		mutate(func(x *model.Settings) { x.MinimizeToTray = on })
	}
	verifyCheck := widget.NewCheck("", nil)
	verifyCheck.Checked = st.VerifyTunnel
	verifyCheck.OnChanged = func(on bool) {
		mutate(func(x *model.Settings) { x.VerifyTunnel = on })
	}
	resolverEntry := widget.NewEntry()
	resolverEntry.SetText(st.DefaultResolver)
	resolverEntry.SetPlaceHolder("1.1.1.1")
	resolverEntry.OnChanged = func(v string) {
		mutate(func(x *model.Settings) { x.DefaultResolver = strings.TrimSpace(v) })
	}

	profileNames := []string{tr("settings.none")}
	for _, p := range a.store.Profiles() {
		profileNames = append(profileNames, p.Name)
	}
	autoSel := widget.NewSelect(profileNames, nil)
	if p, err := a.store.Profile(st.AutoConnect); err == nil {
		autoSel.SetSelected(p.Name)
	} else {
		autoSel.SetSelected(tr("settings.none"))
	}
	autoSel.OnChanged = func(v string) {
		mutate(func(x *model.Settings) {
			if v == tr("settings.none") {
				x.AutoConnect = ""
				return
			}
			if p, err := a.store.ProfileByName(v); err == nil {
				x.AutoConnect = p.ID
			}
		})
	}

	general := newPanel(pal, container.NewVBox(
		sectionTitle(pal, tr("settings.title")),
		row(pal, tr("settings.theme"), themeSel),
		row(pal, tr("settings.accent"), accentSel),
		row(pal, tr("settings.language"), langSel),
		row(pal, tr("settings.autoconnect"), autoSel),
		row(pal, tr("settings.start_min"), minCheck),
		row(pal, tr("settings.tray"), trayCheck),
		row(pal, tr("settings.verify"), verifyCheck),
	))

	proxyPanel := newPanel(pal, container.NewVBox(
		sectionTitle(pal, tr("settings.proxy")),
		row(pal, tr("settings.proxy_host"), hostEntry),
		row(pal, tr("settings.proxy_port"), portEntry),
		row(pal, tr("settings.http"), httpCheck),
		row(pal, tr("settings.http_port"), httpPort),
		row(pal, tr("settings.udp"), udpCheck),
	))

	tuning := newPanel(pal, container.NewVBox(
		sectionTitle(pal, tr("nav.logs")),
		row(pal, tr("settings.debug"), debugCheck),
		row(pal, tr("settings.keepawake"), wakeCheck),
		row(pal, tr("settings.dns"), resolverEntry),
	))

	pathLabel := canvas.NewText(a.store.Path(), pal.TextMuted)
	pathLabel.TextSize = 12
	openBtn := widget.NewButtonWithIcon(tr("settings.open_dir"), theme.FolderOpenIcon(), func() {
		s.revealInFileManager(a.store.Path())
	})
	storage := newPanel(pal, container.NewVBox(
		sectionTitle(pal, tr("settings.storage")),
		container.NewPadded(pathLabel),
		container.NewHBox(container.NewPadded(openBtn), widget.NewButtonWithIcon(tr("common.copy"), theme.ContentCopyIcon(), func() {
			a.clipboardCopy(a.store.ExportURIs())
		})),
	))

	s.root = container.NewVScroll(container.NewVBox(
		container.NewPadded(heading(pal, tr("settings.title"))),
		container.NewPadded(general),
		container.NewPadded(proxyPanel),
		container.NewPadded(tuning),
		container.NewPadded(storage),
	))
	return s
}

func (s *settingsPage) container() fyne.CanvasObject { return s.root }

// row puts a label beside a control with a stable label column. The control is
// the centre object so that entries stretch across the card; in the trailing
// slot Fyne pins it to its MinSize and the text is cut off.
func row(pal Palette, label string, w fyne.CanvasObject) *fyne.Container {
	return fieldRow(pal, label, w)
}

func levelFor(debug bool) logx.Level {
	if debug {
		return logx.LevelDebug
	}
	return logx.LevelInfo
}

func accentName(id string) string {
	if a, ok := Accents[id]; ok {
		return a.Name
	}
	return Accents["blue"].Name
}

func accentIDFromName(name string) string {
	for id, a := range Accents {
		if a.Name == name {
			return id
		}
	}
	return "blue"
}

// revealInFileManager opens the folder that holds the configuration file, using
// the platform's own viewer. Failures only surface a dialog with the path.
func (s *settingsPage) revealInFileManager(path string) {
	var cmd string
	var args []string
	switch runtime.GOOS {
	case "windows":
		cmd, args = "explorer.exe", []string{filepath.Dir(path)}
	case "darwin":
		cmd, args = "open", []string{filepath.Dir(path)}
	default:
		cmd, args = "xdg-open", []string{filepath.Dir(path)}
	}
	if err := exec.Command(cmd, args...).Start(); err != nil {
		dialog.ShowInformation(tr("settings.storage"),
			fmt.Sprintf("%s\n\n%s", path, err), s.app.win)
	}
}
