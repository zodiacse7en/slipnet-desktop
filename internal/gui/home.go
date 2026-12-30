package gui

import (
	"fmt"
	"image/color"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/zodiacse7en/slipnet-desktop/internal/engine"
)

// homePage is the main screen: the connection control, live counters, the
// throughput graph and the proxy addresses to configure in applications.
type homePage struct {
	app *App
	pal Palette

	root fyne.CanvasObject
	dot  *canvas.Circle
	ring *canvas.Circle

	stateText   *canvas.Text
	profileText *canvas.Text
	sessionText *canvas.Text

	actionBtn *widget.Button
	retryBtn  *widget.Button

	upTile     *statTile
	downTile   *statTile
	rateUpTile *statTile
	rateDown   *statTile
	connTile   *statTile
	failTile   *statTile

	graph *sparkline

	usageAddr   *canvas.Text
	usageChrome *widget.Label
	usageEnv    *widget.Label

	proxyRow *fyne.Container
	proxyVal *valueRow
	httpRow  *fyne.Container
	httpVal  *valueRow
	dnsRow   *fyne.Container
	dnsVal   *valueRow
	exitText *canvas.Text
	lastErr  *widget.Label
}

// container returns the scrollable home screen.
func (h *homePage) container() fyne.CanvasObject { return h.root }

// valueRow pairs a value label with a copy button.
type valueRow struct {
	text *canvas.Text
	btn  *widget.Button
}

func newValueRow(pal Palette, label string, onCopy func()) (*fyne.Container, *valueRow) {
	l := canvas.NewText(label, pal.TextMuted)
	l.TextSize = 12
	v := canvas.NewText("—", pal.Text)
	v.TextSize = 14
	btn := widget.NewButtonWithIcon("", theme.ContentCopyIcon(), onCopy)
	btn.Importance = widget.LowImportance
	r := &valueRow{text: v, btn: btn}
	left := container.NewBorder(nil, nil, l, container.NewPadded(v))
	return container.NewBorder(nil, nil, left, btn), r
}

// set updates the value in place, skipping identical writes.
func (r *valueRow) set(value string) {
	if value == "" {
		value = "—"
	}
	if r.text.Text == value {
		return
	}
	r.text.Text = value
	r.text.Refresh()
}

func newHomePage(a *App) *homePage {
	pal := a.palette()
	h := &homePage{app: a, pal: pal}

	h.dot = canvas.NewCircle(pal.TextMuted)
	h.dot.Resize(fyne.NewSize(44, 44))
	h.ring = canvas.NewCircle(color.Transparent)
	h.ring.StrokeColor = pal.Border
	h.ring.StrokeWidth = 2
	h.ring.Resize(fyne.NewSize(58, 58))
	dotStack := container.NewStack(h.ring, container.NewCenter(h.dot))

	h.stateText = canvas.NewText(tr("home.idle"), pal.Text)
	h.stateText.TextSize = 20
	h.stateText.TextStyle = fyne.TextStyle{Bold: true}
	h.profileText = subtitle(pal, tr("home.no_profile"))
	h.sessionText = subtitle(pal, "00:00")

	h.actionBtn = widget.NewButtonWithIcon(tr("home.connect"), theme.MediaPlayIcon(), func() {
		switch a.currentStatus().State {
		case engine.StateConnected, engine.StateConnecting, engine.StateReconnecting:
			a.disconnect()
		default:
			a.connectActive()
		}
	})
	h.actionBtn.Importance = widget.HighImportance
	h.retryBtn = widget.NewButtonWithIcon(tr("home.retry"), theme.ViewRefreshIcon(), func() {
		a.engine.Retry()
		a.connectActive()
	})
	h.retryBtn.Importance = widget.LowImportance

	control := container.NewBorder(nil, nil, container.NewCenter(dotStack),
		container.NewHBox(container.NewPadded(h.actionBtn), container.NewPadded(h.retryBtn)),
		container.NewVBox(h.stateText, h.profileText, h.sessionText))

	h.upTile = newStatTile(pal, tr("home.upload"))
	h.downTile = newStatTile(pal, tr("home.download"))
	h.rateUpTile = newStatTile(pal, tr("home.speed_up"))
	h.rateDown = newStatTile(pal, tr("home.speed_down"))
	h.connTile = newStatTile(pal, tr("home.connections"))
	h.failTile = newStatTile(pal, tr("home.failures"))
	tiles := container.NewGridWrap(fyne.NewSize(176, 88),
		h.upTile, h.downTile, h.rateUpTile, h.rateDown, h.connTile, h.failTile)

	h.graph = newSparkline(pal)
	graphPanel := newPanel(pal, container.NewVBox(
		sectionTitle(pal, tr("home.throughput")),
		container.NewPadded(h.graph),
	))

	h.proxyRow, h.proxyVal = newValueRow(pal, tr("home.proxy"), func() {
		a.clipboardCopy("socks5://" + h.proxyVal.text.Text)
	})
	h.httpRow, h.httpVal = newValueRow(pal, tr("home.http"), func() {
		a.clipboardCopy("http://" + h.httpVal.text.Text)
	})
	h.dnsRow, h.dnsVal = newValueRow(pal, tr("home.dns"), func() {
		a.clipboardCopy(h.dnsVal.text.Text)
	})
	exitLabel, exitVal := kvLive(pal, tr("home.tunnel"))
	h.exitText = exitVal

	h.lastErr = widget.NewLabel("")
	h.lastErr.Wrapping = fyne.TextWrapWord
	h.lastErr.Importance = widget.DangerImportance

	// dnstt.xyz documents the browser flags right next to the proxy address, and
	// that is the step people actually get stuck on, so the desktop client keeps
	// the commands on the main screen instead of in a README.
	h.usageAddr = canvas.NewText("—", pal.TextMuted)
	h.usageAddr.TextSize = 11
	h.usageChrome = commandLine()
	h.usageEnv = commandLine()
	usage := newPanel(pal, container.NewVBox(
		sectionTitle(pal, tr("home.usage")),
		container.NewPadded(h.usageAddr),
		fieldRow(pal, tr("home.usage_chrome"), h.usageChrome),
		widget.NewButtonWithIcon(tr("common.copy"), theme.ContentCopyIcon(), func() {
			a.clipboardCopy(h.usageChrome.Text)
		}),
		fieldRow(pal, tr("home.usage_env"), h.usageEnv),
		widget.NewButtonWithIcon(tr("common.copy"), theme.ContentCopyIcon(), func() {
			a.clipboardCopy(h.usageEnv.Text)
		}),
		container.NewPadded(helpLine(pal, tr("home.usage_firefox_text"))),
	))

	addresses := newPanel(pal, container.NewVBox(
		sectionTitle(pal, tr("settings.proxy")),
		container.NewPadded(h.proxyRow),
		container.NewPadded(h.httpRow),
		container.NewPadded(h.dnsRow),
		container.NewPadded(exitLabel),
		container.NewPadded(h.lastErr),
	))

	statusPanel := newPanel(pal, container.NewVBox(
		container.NewPadded(control),
		widget.NewSeparator(),
		container.NewPadded(tiles),
	))

	h.root = container.NewVScroll(container.NewVBox(
		container.NewPadded(statusPanel),
		container.NewPadded(graphPanel),
		container.NewPadded(addresses),
		container.NewPadded(usage),
	))

	go h.tickSession()
	return h
}

// tickSession refreshes the elapsed-time label while a session is up.
func (h *homePage) tickSession() {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for range t.C {
		if h.app == nil {
			return
		}
		st := h.app.currentStatus()
		if st.State != engine.StateConnected || st.Since.IsZero() {
			continue
		}
		d := time.Since(st.Since)
		fyne.Do(func() {
			h.sessionText.Text = formatDuration(d)
			h.sessionText.Refresh()
		})
	}
}

// update repaints the page from a status snapshot.
func (h *homePage) update(s engine.Status) {
	pal := h.app.palette()
	c := stateColor(pal, s.State)
	h.dot.FillColor = c
	h.dot.Refresh()
	h.ring.StrokeColor = c
	h.ring.Refresh()

	switch s.State {
	case engine.StateConnected:
		h.stateText.Text = tr("home.connect")
		h.actionBtn.SetIcon(theme.MediaStopIcon())
		h.actionBtn.SetText(tr("home.disconnect"))
	case engine.StateConnecting:
		h.stateText.Text = tr("home.connect") + "…"
		h.actionBtn.SetIcon(theme.MediaStopIcon())
		h.actionBtn.SetText(tr("home.disconnect"))
	case engine.StateReconnecting:
		h.stateText.Text = tr("home.reconnecting")
		h.actionBtn.SetIcon(theme.MediaStopIcon())
		h.actionBtn.SetText(tr("home.disconnect"))
	case engine.StateError:
		h.stateText.Text = tr("home.error")
		h.actionBtn.SetIcon(theme.MediaPlayIcon())
		h.actionBtn.SetText(tr("home.connect"))
	default:
		h.stateText.Text = tr("home.idle")
		h.actionBtn.SetIcon(theme.MediaPlayIcon())
		h.actionBtn.SetText(tr("home.connect"))
	}
	h.stateText.Color = pal.Text
	h.stateText.Refresh()

	name := profileLabel(h.app.activeProfile())
	if s.ProfileName != "" {
		name = s.ProfileName + " · " + s.TunnelName
	}
	h.profileText.Text = name
	h.profileText.Refresh()
	if s.State != engine.StateConnected {
		h.sessionText.Text = "00:00"
		h.sessionText.Refresh()
	}

	h.upTile.set(formatBytes(s.Up))
	h.downTile.set(formatBytes(s.Down))
	h.rateUpTile.set(formatRate(s.UpRate))
	h.rateDown.set(formatRate(s.DownRate))
	h.connTile.set(fmtInt(s.Active) + " / " + fmtInt(s.Total))
	h.failTile.set(fmtInt(s.Failures))

	h.proxyVal.set(s.ProxyAddr)
	h.setUsage(s.ProxyAddr)
	h.httpVal.set(s.HTTPAddr)
	h.dnsVal.set(s.DNSAddr)
	if h.exitText != nil {
		h.exitText.Text = orDash(s.Exit)
		h.exitText.Refresh()
	}

	if s.LastError != "" && (s.State == engine.StateError || s.State == engine.StateReconnecting) {
		h.lastErr.SetText(tr("home.error") + ": " + truncate(s.LastError, 200))
	} else {
		h.lastErr.SetText("")
	}
	h.graph.SetSeries(h.app.engine.Series())
}

// fmtInt is a tiny int64 formatter that avoids pulling strconv into this file.
func fmtInt(v int64) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	var digits [20]byte
	i := len(digits)
	for v > 0 {
		i--
		digits[i] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		i--
		digits[i] = '-'
	}
	return string(digits[i:])
}

func orDash(s string) string {
	if s == "" {
		return "—"
	}
	return s
}

// commandLine renders a command the user can select and copy but not edit.
// widget.Entry has no read-only mode in Fyne v2.6.1, so this uses the selectable
// label added in that release: monospace, click-drag to select, no caret.
func commandLine() *widget.Label {
	l := widget.NewLabelWithStyle("", fyne.TextAlignLeading, fyne.TextStyle{Monospace: true})
	l.Selectable = true
	l.Wrapping = fyne.TextWrapBreak
	return l
}

// setUsage rewrites the browser and terminal commands for the running address.
// Empty output means the tunnel is down: the client uses the configured address
// instead so the commands are ready before a session starts.
func (h *homePage) setUsage(addr string) {
	if addr == "" {
		st := h.app.store.Settings()
		host := st.ProxyHost
		if host == "" {
			host = "127.0.0.1"
		}
		port := st.ProxyPort
		if port <= 0 {
			port = 1080
		}
		addr = fmt.Sprintf("%s:%d", host, port)
	}
	h.usageAddr.Text = "SOCKS5 " + addr
	h.usageAddr.Refresh()
	h.usageChrome.Text = fmt.Sprintf("chrome.exe --proxy-server=\"socks5h://%s\"", addr)
	h.usageEnv.Text = fmt.Sprintf("export ALL_PROXY=socks5h://%s", addr)
	h.usageChrome.Refresh()
	h.usageEnv.Refresh()
}
