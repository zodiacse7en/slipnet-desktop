package gui

import (
	"bytes"
	"fmt"
	"image/png"
	"io"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/boombuler/barcode"
	"github.com/boombuler/barcode/qr"

	"github.com/zodiacse7en/slipnet-desktop/internal/logx"
	"github.com/zodiacse7en/slipnet-desktop/internal/model"
	"github.com/zodiacse7en/slipnet-desktop/internal/scanner"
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
// sheet. Long configs use a high error-correction level only if they still fit.
func (a *App) qrDialog(p *model.Profile) {
	pal := a.palette()
	uri := model.URI(p)
	img, err := qrImage(uri, 420)
	if err != nil {
		dialog.ShowInformation(tr("profiles.qr"),
			fmt.Sprintf("The config is %d characters, which is too long for a QR code:\n\n%v", len(uri), err), a.win)
		return
	}
	img.Resize(fyne.NewSize(360, 360))
	info := canvas.NewText(fmt.Sprintf("%s · %d characters", p.Name, len(uri)), pal.TextMuted)
	info.TextSize = 12
	content := container.NewVBox(container.NewCenter(img), container.NewPadded(info))
	d := dialog.NewCustom(tr("profiles.qr"), tr("common.close"), container.NewPadded(content), a.win)
	d.Resize(fyne.NewSize(430, 470))
	d.Show()
}

// qrImage encodes text into a PNG-backed fyne image.
func qrImage(text string, size int) (*canvas.Image, error) {
	code, err := qr.Encode(text, qr.L, qr.Auto)
	if err != nil {
		return nil, err
	}
	code, err = barcode.Scale(code, size, size)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, code); err != nil {
		return nil, err
	}
	return canvas.NewImageFromResource(fyne.NewStaticResource("qr.png", buf.Bytes())), nil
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
		wrapLabel(pal, fmt.Sprintf("Built with Go %s, Fyne %s", runtimeVersion(), fyneVersion())),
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

// scanHelp explains the scanner requirements next to the results table.
func scanHelp() string {
	return "A resolver must answer UDP, allow TXT lookups, support EDNS(0) large " +
		"payloads, return a real NXDOMAIN for random names, not truncate large " +
		"answers, and reply quickly. Each pass scores one point, out of 6."
}

var _ = scanner.BuiltIn
