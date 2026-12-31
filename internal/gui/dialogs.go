package gui

import (
	"fmt"
	"image"
	"image/color"
	"io"
	"runtime"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/boombuler/barcode/qr"

	"github.com/zodiacse7en/slipnet-desktop/internal/logx"
	"github.com/zodiacse7en/slipnet-desktop/internal/model"
)

// importDialog accepts one or more slipnet:// (or vless://) configs, which is how
// profiles move from the Android app to the desktop.
func (a *App) importDialog() {
	pal := a.palette()
	entry := widget.NewMultiLineEntry()
	entry.SetMinRowsVisible(10)
	entry.SetPlaceHolder("slipnet://...\nvless://...")
	note := canvas.NewText(tr("editor.info_import"), pal.TextMuted)
	note.TextSize = 12

	content := container.NewVBox(container.NewPadded(entry), container.NewPadded(note))
	d := dialog.NewCustomConfirm(tr("profiles.import"), tr("common.apply"), tr("common.cancel"),
		content, func(ok bool) {
			if !ok {
				return
			}
			text := strings.TrimSpace(entry.Text)
			if text == "" {
				return
			}
			added, err := a.store.ImportURI(text)
			if err != nil {
				a.bus.Logf(logx.LevelWarn, "ui", "import: %v", err)
			}
			if len(added) > 0 {
				a.bus.Logf(logx.LevelInfo, "ui", "imported %d profile(s)", len(added))
			}
			a.profiles.reload()
			a.showPage(pageProfiles)
			if len(added) == 0 {
				a.errorDialog(fmt.Errorf("nothing could be imported: %v", err))
			}
		}, a.win)
	d.Resize(fyne.NewSize(640, 460))
	d.Show()
}

// exportDialog shows every config so it can be copied or written to a file.
func (a *App) exportDialog() {
	pal := a.palette()
	text := a.store.ExportURIs()
	if strings.TrimSpace(text) == "" {
		a.infoDialog(tr("profiles.export"), tr("profiles.empty"))
		return
	}
	entry := widget.NewMultiLineEntry()
	entry.SetMinRowsVisible(8)
	entry.SetText(text)
	content := container.NewVBox(
		container.NewPadded(canvas.NewText(tr("editor.info_export"), pal.TextMuted)),
		container.NewPadded(entry),
	)
	buttons := container.NewHBox(
		widget.NewButtonWithIcon(tr("common.copy"), theme.ContentCopyIcon(), func() { a.clipboardCopy(text) }),
		widget.NewButtonWithIcon(tr("logs.save"), theme.DocumentSaveIcon(), func() {
			dialog.ShowFileSave(func(w fyne.URIWriteCloser, err error) {
				if err != nil || w == nil {
					return
				}
				defer w.Close()
				if _, err := io.WriteString(w, text); err != nil {
					a.errorDialog(err)
					return
				}
				a.bus.Logf(logx.LevelInfo, "ui", "configs saved to %s", w.URI())
			}, a.win)
		}),
	)
	d := dialog.NewCustom(tr("profiles.export"), tr("common.close"),
		container.NewVBox(container.NewPadded(buttons), content), a.win)
	d.Resize(fyne.NewSize(700, 480))
	d.Show()
}

// qrDialog renders the profile config as a QR code, matching the Android share
// sheet. The config is also shown as text, so a phone that refuses to scan
// the picture can still be handed the link by hand.
func (a *App) qrDialog(p *model.Profile) {
	pal := a.palette()
	uri := model.URI(p)
	img, err := qrImage(uri, qrDisplaySize)
	if err != nil {
		dialog.ShowInformation(tr("profiles.qr"),
			fmt.Sprintf("The config is %d characters, which is too long for a QR code:\n\n%v", len(uri), err), a.win)
		return
	}
	info := canvas.NewText(fmt.Sprintf("%s · %d characters", p.Name, len(uri)), pal.TextMuted)
	info.TextSize = 12
	link := widget.NewMultiLineEntry()
	link.SetMinRowsVisible(2)
	link.SetText(uri)
	link.Disable()
	copyBtn := widget.NewButtonWithIcon(tr("common.copy"), theme.ContentCopyIcon(), func() {
		a.clipboardCopy(uri)
	})
	content := container.NewVBox(
		container.NewCenter(img),
		container.NewPadded(info),
		container.NewPadded(link),
		container.NewPadded(container.NewHBox(container.NewPadded(copyBtn))),
	)
	d := dialog.NewCustom(tr("profiles.qr"), tr("common.close"), container.NewPadded(content), a.win)
	// The dialog is sized to the code, so the picture is never cut off.
	m := img.MinSize()
	d.Resize(fyne.NewSize(m.Width+90, m.Height+250))
	d.Show()
}

// qrDisplaySize is the width and height the QR code is drawn at, in pixels.
const qrDisplaySize = 320

// qrImage encodes text into a QR code and returns it as a fyne image.
//
// Two things here are not optional. The code is drawn module by module with
// four modules of white margin around it, because a phone scanner refuses a
// code that touches the edge of the picture. And the returned image is given
// an explicit minimum size: a fyne image that is not told how big it is
// claims to be one pixel wide, and the layout that centres it then squeezes
// the whole code into that single pixel - which is why the share dialog used
// to show a dot instead of a QR code.
func qrImage(text string, size int) (*canvas.Image, error) {
	code, err := qr.Encode(text, qr.L, qr.Auto)
	if err != nil {
		return nil, err
	}
	modules := code.Bounds().Dx()
	if modules <= 0 {
		return nil, fmt.Errorf("the QR code came out empty")
	}
	const quiet = 4 // the margin the specification asks for, in modules
	total := modules + 2*quiet
	scale := size / total
	if scale < 2 {
		// Below two pixels per module a phone cannot tell the modules apart.
		scale = 2
	}
	dim := total * scale

	pix := image.NewGray(image.Rect(0, 0, dim, dim))
	for i := range pix.Pix {
		pix.Pix[i] = 0xff // white
	}
	for y := 0; y < modules; y++ {
		for x := 0; x < modules; x++ {
			if !darkModule(code.At(x, y)) {
				continue
			}
			ox := (x + quiet) * scale
			oy := (y + quiet) * scale
			for dy := 0; dy < scale; dy++ {
				row := (oy+dy)*pix.Stride + ox
				for dx := 0; dx < scale; dx++ {
					pix.Pix[row+dx] = 0x00
				}
			}
		}
	}

	res := canvas.NewImageFromImage(pix)
	res.FillMode = canvas.ImageFillContain
	res.ScaleMode = canvas.ImageScalePixels
	res.SetMinSize(fyne.NewSize(float32(dim), float32(dim)))
	res.Resize(fyne.NewSize(float32(dim), float32(dim)))
	return res, nil
}

// darkModule reports whether a module of the QR code is one of the dark ones.
func darkModule(c color.Color) bool {
	r, g, b, _ := c.RGBA()
	return r < 0x8000 && g < 0x8000 && b < 0x8000
}

// aboutDialog describes the build and links the upstream project.
func (a *App) aboutDialog() {
	pal := a.palette()
	body := container.NewVBox(
		heading(pal, tr("app.title")+" "+tr("app.subtitle")),
		canvas.NewText(Version, pal.TextMuted),
		widget.NewSeparator(),
		wrapLabel(pal, tr("about.body")),
		widget.NewSeparator(),
		wrapLabel(pal, fmt.Sprintf("%s: https://github.com/anonvector/SlipNet\n%s: %s\n%s: %s",
			tr("about.upstream"), tr("about.repo"), "https://github.com/zodiacse7en/slipnet-desktop",
			tr("settings.storage"), a.store.Path())),
		wrapLabel(pal, "Built with "+runtime.Version()+" and Fyne 2.6"),
	)
	d := dialog.NewCustom(tr("about.title"), tr("common.close"), container.NewPadded(body), a.win)
	d.Resize(fyne.NewSize(560, 420))
	d.Show()
}

// wrapLabel is a paragraph-style text block.
func wrapLabel(pal Palette, text string) *widget.Label {
	l := widget.NewLabel(text)
	l.Wrapping = fyne.TextWrapWord
	return l
}

// saveDiagnostics writes a redacted support bundle: version, settings, a summary
// of every profile and the recent log. WhiteDNS publishes the same rule for its
// logs — keys and credentials never leave the machine — so any profile link and
// any obvious secret is stripped here before the text is offered for saving.
func (a *App) saveDiagnostics() {
	text := a.diagnosticsText()
	dialog.ShowFileSave(func(w fyne.URIWriteCloser, err error) {
		if err != nil {
			a.errorDialog(err)
			return
		}
		if w == nil {
			return
		}
		defer w.Close()
		if _, err := io.WriteString(w, text); err != nil {
			a.errorDialog(err)
			return
		}
		a.bus.Logf(logx.LevelInfo, "ui", "diagnostics written to %s", w.URI())
	}, a.win)
}

// diagnosticsText builds the redacted report.
func (a *App) diagnosticsText() string {
	var b strings.Builder
	st := a.engine.Status()
	s := a.store.Settings()
	fmt.Fprintf(&b, "SlipNet Desktop %s\n", Version)
	fmt.Fprintf(&b, "os: %s/%s\n", runtime.GOOS, runtime.GOARCH)
	fmt.Fprintf(&b, "config: %s\n", a.store.Path())
	fmt.Fprintf(&b, "\n[status]\nstate: %s\nprofile: %s\ntunnel: %s\nretries: %d\nproxy: %s\nhttp: %s\ndns: %s\nexit: %s\nlast error: %s\n",
		st.State, st.ProfileName, st.TunnelName, st.Retries, st.ProxyAddr, st.HTTPAddr, st.DNSAddr, st.Exit, orDash(st.LastError))
	fmt.Fprintf(&b, "\n[settings]\ntheme: %s\nlanguage: %s\naccent: %s\nproxy: %s:%d (http %v)\nudp: %v\ndebug: %v\nresolver: %s\n",
		s.Theme, s.Language, s.Accent, s.ProxyHost, s.ProxyPort, s.HTTPProxy, s.AllowUDP, s.DebugLog, s.DefaultResolver)
	fmt.Fprintf(&b, "\n[profiles]\n")
	for _, p := range a.store.Profiles() {
		meta := p.Meta()
		fmt.Fprintf(&b, "- %s | %s | domain=%s | resolvers=%d | socks=%s:%d | ssh=%v\n",
			p.Name, meta.Name, p.Domain, len(p.Resolvers), p.ListenHost, p.ListenPort, p.UsesSSH())
	}
	fmt.Fprintf(&b, "\n[log]\n")
	for _, e := range a.bus.History(logx.LevelDebug) {
		b.WriteString(redact(e.Format()))
		b.WriteString("\n")
	}
	return redact(b.String())
}

// redact strips tunnel config links and secret-looking assignments, which are the
// two ways a log can carry a key.
func redact(s string) string {
	for _, marker := range []string{"slipnet://", "vless://", "ss://", "socks5://user"} {
		for i := strings.Index(strings.ToLower(s), marker); i >= 0; i = strings.Index(strings.ToLower(s), marker) {
			end := i + len(marker)
			for end < len(s) && s[end] != ' ' && s[end] != '\n' && s[end] != '"' && s[end] != ',' {
				end++
			}
			s = s[:i] + "[config redacted]" + s[end:]
		}
	}
	for _, key := range []string{"key=", "password=", "pass=", "token=", "secret="} {
		i := strings.Index(strings.ToLower(s), key)
		if i < 0 {
			continue
		}
		end := i + len(key)
		for end < len(s) && s[end] != ' ' && s[end] != '\n' && s[end] != '"' && s[end] != ',' {
			end++
		}
		s = s[:i+len(key)] + "[redacted]" + s[end:]
	}
	return s
}
