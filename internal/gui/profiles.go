package gui

import (
	"fmt"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/zodiacse7en/slipnet-desktop/internal/engine"
	"github.com/zodiacse7en/slipnet-desktop/internal/model"
)

// profilesPage lists every saved profile with its actions.
type profilesPage struct {
	app *App
	pal Palette

	root   fyne.CanvasObject
	list   *fyne.Container
	empty  *widget.Label
	status *canvas.Text

	// lastShown avoids rebuilding every card on each one-second status tick.
	lastShown engine.Status
}

func newProfilesPage(a *App) *profilesPage {
	pal := a.palette()
	p := &profilesPage{app: a, pal: pal}

	newBtn := widget.NewButtonWithIcon(tr("profiles.add"), theme.ContentAddIcon(), func() {
		a.editProfile(nil)
	})
	newBtn.Importance = widget.HighImportance
	importBtn := widget.NewButtonWithIcon(tr("profiles.import"), theme.ContentPasteIcon(), a.importDialog)
	exportBtn := widget.NewButtonWithIcon(tr("profiles.export"), theme.DocumentSaveIcon(), a.exportDialog)

	p.list = container.NewVBox()
	p.empty = widget.NewLabel(tr("profiles.empty"))
	p.empty.Wrapping = fyne.TextWrapWord
	p.status = subtitle(pal, "")

	header := container.NewBorder(nil, nil,
		container.NewVBox(heading(pal, tr("profiles.title")), p.status),
		container.NewHBox(container.NewPadded(newBtn), container.NewPadded(importBtn), container.NewPadded(exportBtn)),
		nil)

	p.root = container.NewBorder(header, nil, nil, nil,
		container.NewVScroll(container.NewPadded(container.NewVBox(p.empty, p.list))))
	p.reload()
	return p
}

func (p *profilesPage) container() fyne.CanvasObject { return p.root }

// reload rebuilds the list from the store.
func (p *profilesPage) reload() {
	if p == nil || p.list == nil {
		return
	}
	pal := p.app.palette()
	profiles := p.app.store.Profiles()
	p.list.Objects = nil
	for _, pr := range profiles {
		p.list.Add(p.card(pr))
	}
	if len(profiles) == 0 {
		p.empty.Show()
	} else {
		p.empty.Hide()
	}
	p.status.Text = fmt.Sprintf("%d %s", len(profiles), tr("profiles.count"))
	p.status.Color = pal.TextMuted
	p.status.Refresh()
	p.list.Refresh()
}

// card renders one profile with its inline actions.
func (p *profilesPage) card(pr *model.Profile) fyne.CanvasObject {
	pal := p.app.palette()
	st := p.app.currentStatus()
	active := p.app.store.ActiveID() == pr.ID
	connected := st.ProfileID == pr.ID && st.State == engine.StateConnected
	meta := pr.Meta()

	name := canvas.NewText(pr.Name, pal.Text)
	name.TextSize = 16
	name.TextStyle = fyne.TextStyle{Bold: true}

	lineColor := pal.TextMuted
	if !meta.Supports {
		lineColor = pal.Warning
	}
	line := canvas.NewText(meta.Name+" · "+orDash(pr.Domain), lineColor)
	line.TextSize = 12

	var bits []string
	if len(pr.Resolvers) > 0 {
		bits = append(bits, fmt.Sprintf("%d resolvers", len(pr.Resolvers)))
	}
	bits = append(bits, fmt.Sprintf("SOCKS5 :%d", pr.ListenPort))
	if pr.UsesSSH() {
		bits = append(bits, "SSH")
	}
	if pr.SSHTlsEnabled {
		bits = append(bits, "TLS")
	}
	if pr.SSHWsEnabled {
		bits = append(bits, "WS")
	}
	if pr.ExpirationDate > 0 {
		bits = append(bits, "expires "+time.UnixMilli(pr.ExpirationDate).Format("2006-01-02"))
	}
	if pr.LastConnectedAt > 0 {
		bits = append(bits, "last seen "+time.UnixMilli(pr.LastConnectedAt).Format("2006-01-02 15:04"))
	}
	if pr.Pinned {
		bits = append(bits, "pinned")
	}
	detailText := strings.Join(bits, " · ")
	detailColor := pal.TextMuted
	// A running profile shows its live engine state instead of a static line.
	if st.ProfileID == pr.ID && st.State != engine.StateDisconnected {
		badge := "● " + string(st.State)
		if st.State == engine.StateReconnecting && st.Retries > 0 {
			badge += fmt.Sprintf(" (retry %d)", st.Retries)
		}
		if st.State == engine.StateError && st.LastError != "" {
			badge += ": " + truncate(st.LastError, 60)
		}
		detailText = badge + "\n" + detailText
		detailColor = stateColor(pal, st.State)
	}
	details := canvas.NewText(detailText, detailColor)
	details.TextSize = 11
	if msg := pr.Validate(); msg != "" && !meta.Supports {
		details.Text = tr("common.unsupported") + ": " + msg
		details.Color = pal.Warning
	}

	body := container.NewVBox(name, line, details)

	connectBtn := widget.NewButtonWithIcon(tr("profiles.connect"), theme.MediaPlayIcon(), func() {
		p.app.store.SetActive(pr.ID)
		p.app.connectID(pr.ID)
	})
	connectBtn.Importance = widget.HighImportance

	selectBtn := widget.NewButtonWithIcon(tr("profiles.select"), theme.ConfirmIcon(), func() {
		p.app.store.SetActive(pr.ID)
		p.reload()
	})
	if active {
		selectBtn.Importance = widget.HighImportance
	}
	editBtn := widget.NewButtonWithIcon(tr("profiles.edit"), theme.DocumentCreateIcon(), func() {
		p.app.editProfile(pr)
	})
	scanBtn := widget.NewButtonWithIcon(tr("nav.scanner"), theme.SearchIcon(), func() {
		p.app.store.SetActive(pr.ID)
		if p.app.scanner != nil {
			p.app.scanner.setProfile(pr.ID)
		}
		p.app.showPage(pageScanner)
	})
	moreBtn := widget.NewButtonWithIcon("", theme.MoreVerticalIcon(), func() { p.menu(pr) })
	moreBtn.Importance = widget.LowImportance

	actions := container.NewVBox(
		container.NewPadded(selectBtn),
		container.NewPadded(connectBtn),
		container.NewPadded(editBtn),
		container.NewPadded(scanBtn),
		container.NewPadded(moreBtn),
	)

	top := container.NewBorder(nil, nil, nil, actions, body)
	card := newPanel(pal, container.NewVBox(top, statusLine(pal, active, connected)))
	if connected {
		card.surface.StrokeColor = pal.Connected
		card.surface.StrokeWidth = 2
	} else if active {
		card.surface.StrokeColor = pal.Primary
		card.surface.StrokeWidth = 2
	}
	return card
}

// statusLine marks the selected and connected profiles in the card footer.
func statusLine(pal Palette, active, connected bool) fyne.CanvasObject {
	if !active && !connected {
		return widget.NewLabel("")
	}
	txt := ""
	if active {
		txt = "★ " + tr("profiles.selected")
	}
	if connected {
		if txt != "" {
			txt += "   "
		}
		txt = "● " + tr("common.connected")
	}
	fg := pal.Primary
	if connected {
		fg = pal.Connected
	}
	l := canvas.NewText(txt, fg)
	l.TextSize = 11
	return l
}

// menu opens the secondary actions for a profile.
func (p *profilesPage) menu(pr *model.Profile) {
	var d dialog.Dialog
	close := func() {
		if d != nil {
			d.Hide()
		}
	}
	buttons := container.NewVBox(
		widget.NewButtonWithIcon(tr("profiles.qr"), theme.GridIcon(), func() {
			close()
			p.app.qrDialog(pr)
		}),
		widget.NewButtonWithIcon(tr("common.copy"), theme.ContentCopyIcon(), func() {
			close()
			p.app.clipboardCopy(model.URI(pr))
		}),
		widget.NewButtonWithIcon(tr("profiles.duplicate"), theme.ContentAddIcon(), func() {
			close()
			p.duplicate(pr)
		}),
		widget.NewButtonWithIcon(boolLabel(pr.Pinned, tr("profiles.pin"), tr("profiles.unpin")), theme.ListIcon(), func() {
			close()
			pr.Pinned = !pr.Pinned
			_ = p.app.store.SaveProfile(pr)
			p.reload()
		}),
		widget.NewButtonWithIcon(tr("profiles.delete"), theme.DeleteIcon(), func() {
			close()
			p.confirmDelete(pr)
		}),
	)
	d = dialog.NewCustom(pr.Name, tr("common.close"), container.NewPadded(buttons), p.app.win)
	d.Resize(fyne.NewSize(300, 330))
	d.Show()
}

func (p *profilesPage) duplicate(pr *model.Profile) {
	dup := pr.Clone()
	dup.ID = ""
	dup.Name = pr.Name + " (copy)"
	dup.IsActive = false
	dup.Pinned = false
	dup.SortOrder = 0
	dup.LastConnectedAt = 0
	if err := p.app.store.SaveProfile(dup); err != nil {
		p.app.errorDialog(err)
		return
	}
	p.reload()
}

func (p *profilesPage) confirmDelete(pr *model.Profile) {
	p.app.confirmDialog(tr("profiles.delete"),
		fmt.Sprintf("Delete %q? Export it first if you want to keep the config.", pr.Name), func() {
			if pr.ID == p.app.engine.Status().ProfileID {
				p.app.disconnect()
			}
			if err := p.app.store.DeleteProfile(pr.ID); err != nil {
				p.app.errorDialog(err)
			}
			p.reload()
		})
}

// updateActive repaints the list when the selection or session changed.
func (p *profilesPage) updateActive(s engine.Status) {
	if p == nil {
		return
	}
	changed := s.State != p.lastShown.State || s.ProfileID != p.lastShown.ProfileID ||
		s.Retries != p.lastShown.Retries || s.Active != p.lastShown.Active
	p.lastShown = s
	if changed && p.app.currentPage() == pageProfiles {
		p.reload()
	}
}

func boolLabel(cond bool, yes, no string) string {
	if cond {
		return no
	}
	return yes
}
