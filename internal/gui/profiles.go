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
//
// The card is two lines and a row of icons: the name with the transport beside
// it, the numbers underneath, and the actions to the right of both. It used to
// be three lines of text, a footer and five stacked buttons, so a list of
// profiles was mostly buttons.
func (p *profilesPage) card(pr *model.Profile) fyne.CanvasObject {
	pal := p.app.palette()
	st := p.app.currentStatus()
	active := p.app.store.ActiveID() == pr.ID
	connected := st.ProfileID == pr.ID && st.State == engine.StateConnected
	meta := pr.Meta()

	// The selected profile wears a star. The card used to say so in a footer
	// of its own, which cost a line per profile.
	nameText := pr.Name
	if active {
		nameText = "★ " + nameText
	}
	name := canvas.NewText(nameText, pal.Text)
	name.TextSize = 15
	name.TextStyle = fyne.TextStyle{Bold: true}

	// The transport and the domain lead the second line, with the numbers
	// after them. Beside the name they read as part of it, which is
	// confusing when the profile is called something like "Berlin DNSTT".
	lineColor := pal.TextMuted
	if !meta.Supports {
		lineColor = pal.Warning
	}

	bits := make([]string, 0, 8)
	bits = append(bits, meta.Name+" · "+orDash(pr.Domain))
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
	detailColor := lineColor
	// A running profile shows its live engine state in front of the facts.
	if st.ProfileID == pr.ID && st.State != engine.StateDisconnected {
		badge := "● " + string(st.State)
		if st.State == engine.StateReconnecting && st.Retries > 0 {
			badge += fmt.Sprintf(" (retry %d)", st.Retries)
		}
		if st.State == engine.StateError && st.LastError != "" {
			badge += ": " + truncate(st.LastError, 60)
		}
		detailText = badge + " · " + detailText
		detailColor = stateColor(pal, st.State)
	}
	details := canvas.NewText(detailText, detailColor)
	details.TextSize = 12
	if msg := pr.Validate(); msg != "" && !meta.Supports {
		details.Text = tr("common.unsupported") + ": " + msg
		details.Color = pal.Warning
	}

	// Two lines is the whole card: the name, then everything else.
	summary := container.NewVBox(name, details)

	connectBtn := widget.NewButtonWithIcon("", theme.MediaPlayIcon(), func() {
		p.app.store.SetActive(pr.ID)
		p.app.connectID(pr.ID)
	})
	connectBtn.Importance = widget.HighImportance

	selectBtn := widget.NewButtonWithIcon("", theme.ConfirmIcon(), func() {
		p.app.store.SetActive(pr.ID)
		p.reload()
	})
	if active {
		selectBtn.Importance = widget.HighImportance
	}
	editBtn := widget.NewButtonWithIcon("", theme.DocumentCreateIcon(), func() {
		p.app.editProfile(pr)
	})
	scanBtn := widget.NewButtonWithIcon("", theme.SearchIcon(), func() {
		p.app.store.SetActive(pr.ID)
		if p.app.scanner != nil {
			p.app.scanner.setProfile(pr.ID)
		}
		p.app.showPage(pageScanner)
	})
	moreBtn := widget.NewButtonWithIcon("", theme.MoreVerticalIcon(), func() { p.menu(pr) })
	moreBtn.Importance = widget.LowImportance

	// The actions sit in a row: stacked vertically they made every profile
	// five rows tall, and the list of profiles was mostly buttons.
	actions := container.NewHBox(
		container.NewPadded(selectBtn),
		container.NewPadded(connectBtn),
		container.NewPadded(editBtn),
		container.NewPadded(scanBtn),
		container.NewPadded(moreBtn),
	)

	card := newPanel(pal, container.NewBorder(nil, nil, nil, actions, summary))
	if connected {
		card.surface.StrokeColor = pal.Connected
		card.surface.StrokeWidth = 2
	} else if active {
		card.surface.StrokeColor = pal.Primary
		card.surface.StrokeWidth = 2
	}
	return card
}

// menu opens the secondary actions for a profile.
//
// It is a list of rows - an icon and a label each - rather than a column of
// wide buttons with the label centred over the icon, which is what made the
// menu read as a wall of buttons.
func (p *profilesPage) menu(pr *model.Profile) {
	var d dialog.Dialog
	close := func() {
		if d != nil {
			d.Hide()
		}
	}
	item := func(label string, icon fyne.Resource, action func()) *widget.Button {
		b := widget.NewButtonWithIcon("", icon, func() {
			close()
			action()
		})
		b.SetText(label)
		b.Alignment = widget.ButtonAlignLeading
		b.Importance = widget.LowImportance
		return b
	}
	buttons := container.NewVBox(
		item(tr("profiles.qr"), theme.GridIcon(), func() { p.app.qrDialog(pr) }),
		item(tr("common.copy"), theme.ContentCopyIcon(), func() { p.app.clipboardCopy(model.URI(pr)) }),
		item(tr("profiles.duplicate"), theme.ContentAddIcon(), func() { p.duplicate(pr) }),
		item(boolLabel(pr.Pinned, tr("profiles.pin"), tr("profiles.unpin")), theme.ListIcon(), func() {
			pr.Pinned = !pr.Pinned
			_ = p.app.store.SaveProfile(pr)
			p.reload()
		}),
		item(tr("profiles.delete"), theme.DeleteIcon(), func() { p.confirmDelete(pr) }),
	)
	d = dialog.NewCustom(pr.Name, tr("common.close"), container.NewPadded(buttons), p.app.win)
	d.Resize(fyne.NewSize(260, 280))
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
	// Only the things the card shows are compared. The number of open
	// connections changes on every request, and rebuilding every card for it
	// made the list expensive to look at.
	changed := s.State != p.lastShown.State || s.ProfileID != p.lastShown.ProfileID ||
		s.Retries != p.lastShown.Retries || s.LastError != p.lastShown.LastError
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
