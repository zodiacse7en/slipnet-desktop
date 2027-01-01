package gui

import (
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/widget"

	"github.com/zodiacse7en/slipnet-desktop/internal/model"
)

// topPopup returns the dialog that is on top of the window, if any.
func topPopup(a *App) *widget.PopUp {
	overlays := a.win.Canvas().Overlays().List()
	if len(overlays) == 0 {
		return nil
	}
	popup, _ := overlays[len(overlays)-1].(*widget.PopUp)
	return popup
}

// overlayCount returns how many dialogs are stacked on the window.
func overlayCount(a *App) int {
	return len(a.win.Canvas().Overlays().List())
}

// dialogForm returns the form inside the topmost dialog, if there is one.
func dialogForm(a *App) *widget.Form {
	popup := topPopup(a)
	if popup == nil {
		return nil
	}
	var found *widget.Form
	walkContainers(popup.Content, func(o fyne.CanvasObject) {
		if f, ok := o.(*widget.Form); ok && found == nil {
			found = f
		}
	})
	return found
}

// formSelect returns the select of the field with the given label.
func formSelect(t *testing.T, a *App, label string) *widget.Select {
	t.Helper()
	form := dialogForm(a)
	if form == nil {
		t.Fatalf("the dialog has no form")
	}
	for _, item := range form.Items {
		if item.Text != label {
			continue
		}
		if sel, ok := item.Widget.(*widget.Select); ok {
			return sel
		}
	}
	t.Fatalf("the form has no %q select", label)
	return nil
}

// formHasField reports whether the form shows a field with the given label.
func formHasField(a *App, label string) bool {
	form := dialogForm(a)
	if form == nil {
		return false
	}
	for _, item := range form.Items {
		if item.Text == label {
			return true
		}
	}
	return false
}

// TestSavingAValidProfileClosesTheEditor covers the complaint that a profile
// had to be saved twice before the window closed: the editor opened a second
// window instead of closing, so the first click looked like it had done
// nothing.
func TestSavingAValidProfileClosesTheEditor(t *testing.T) {
	a, store := headlessApp(t)
	p := sampleConfig()
	if err := store.SaveProfile(p); err != nil {
		t.Fatalf("save: %v", err)
	}

	a.editProfile(p)
	if overlayCount(a) != 1 {
		t.Fatalf("the editor did not open (%d windows)", overlayCount(a))
	}

	tapButton(t, a, tr("editor.save"))

	if got := overlayCount(a); got != 0 {
		t.Errorf("%d windows are still open; the save did not close the editor", got)
	}
	saved, err := store.Profile(p.ID)
	if err != nil {
		t.Fatalf("the profile was not saved: %v", err)
	}
	if saved.Name != p.Name {
		t.Errorf("the saved profile is %q, want %q", saved.Name, p.Name)
	}
}

// TestChangingTheTunnelTypeKeepsOneWindow covers the same complaint for the
// tunnel type: picking another kind used to close the form and open another
// one, which read as "the window did not close".
func TestChangingTheTunnelTypeKeepsOneWindow(t *testing.T) {
	a, store := headlessApp(t)
	p := sampleConfig()
	if err := store.SaveProfile(p); err != nil {
		t.Fatalf("save: %v", err)
	}
	a.editProfile(p)
	if overlayCount(a) != 1 {
		t.Fatalf("the editor did not open (%d windows)", overlayCount(a))
	}
	before := topPopup(a)

	sel := formSelect(t, a, tr("editor.tunnel"))
	sel.SetSelected("SOCKS5 Proxy")

	if topPopup(a) != before {
		t.Fatal("the tunnel type opened a second window; the form must be rebuilt in place")
	}
	// The form must now show the fields of the new kind and hide the ones
	// that do not belong to it.
	if formHasField(a, tr("editor.pubkey")) {
		t.Error("the Noise key is still on the form for a SOCKS5 profile")
	}
	if !formHasField(a, tr("editor.socks_server_port")) {
		t.Error("the SOCKS5 port is missing after the change")
	}

	tapButton(t, a, tr("editor.save"))
	if got := overlayCount(a); got != 0 {
		t.Errorf("%d windows are still open after saving", got)
	}
	saved, err := store.Profile(p.ID)
	if err != nil {
		t.Fatalf("the profile was not saved: %v", err)
	}
	if saved.Tunnel != model.TunnelSOCKS5 {
		t.Errorf("the saved profile uses %q, want %q", saved.Tunnel, model.TunnelSOCKS5)
	}
}

// TestChoosingTheSSHTunnelKeepsIt covers the bug where picking "DNSTT + SSH"
// from the tunnel list answered "DNSTT": the lookup took the first tunnel
// whose name was a prefix of the label, so the profile was silently turned
// into a plain one and the SSH settings never appeared.
func TestChoosingTheSSHTunnelKeepsIt(t *testing.T) {
	a, store := headlessApp(t)
	p := sampleConfig()
	p.SSHUser = "operator"
	if err := store.SaveProfile(p); err != nil {
		t.Fatalf("save: %v", err)
	}
	a.editProfile(p)

	sel := formSelect(t, a, tr("editor.tunnel"))
	sel.SetSelected("DNSTT + SSH")

	tapButton(t, a, tr("editor.save"))
	if got := overlayCount(a); got != 0 {
		t.Fatalf("%d windows are still open after saving", got)
	}
	saved, err := store.Profile(p.ID)
	if err != nil {
		t.Fatalf("the profile was not saved: %v", err)
	}
	if saved.Tunnel != model.TunnelDNSTTSSH {
		t.Errorf("the saved profile uses %q, want %q", saved.Tunnel, model.TunnelDNSTTSSH)
	}
	if !saved.UsesSSH() {
		t.Error("the saved profile does not chain SSH")
	}
}

// TestAnIncompleteProfileKeepsTheSameWindow covers the other half of the
// complaint: a profile that misses something stays in the same window with
// the complaint on it, instead of a new window opening on top.
func TestAnIncompleteProfileKeepsTheSameWindow(t *testing.T) {
	a, store := headlessApp(t)
	p := sampleConfig()
	p.DNSTTPublicKey = ""
	if err := store.SaveProfile(p); err != nil {
		t.Fatalf("save: %v", err)
	}
	a.editProfile(p)
	before := topPopup(a)

	tapButton(t, a, tr("editor.save"))

	if topPopup(a) != before {
		t.Fatal("the complaint opened a second window")
	}
	if overlayCount(a) != 1 {
		t.Fatalf("%d windows are open; the editor must stay open", overlayCount(a))
	}
	// The work is not lost: the profile is stored even though it is not
	// complete yet.
	saved, err := store.Profile(p.ID)
	if err != nil {
		t.Fatalf("the profile was not stored: %v", err)
	}
	if saved.Name != p.Name {
		t.Errorf("the stored profile is %q, want %q", saved.Name, p.Name)
	}
}

// TestTheTransportDecidesWhichFieldsAreShown covers the request to leave out
// the settings that mean nothing for the chosen transport: a DoH tunnel has
// no resolvers, and no other tunnel has a DoH URL.
func TestTheTransportDecidesWhichFieldsAreShown(t *testing.T) {
	a, store := headlessApp(t)
	p := sampleConfig()
	if err := store.SaveProfile(p); err != nil {
		t.Fatalf("save: %v", err)
	}
	a.editProfile(p)

	if !formHasField(a, tr("editor.resolvers")) {
		t.Error("a UDP tunnel has no resolver field")
	}
	if formHasField(a, tr("editor.doh_url")) {
		t.Error("a UDP tunnel must not show the DoH URL")
	}

	sel := formSelect(t, a, tr("editor.transport"))
	sel.SetSelected("doh")

	if formHasField(a, tr("editor.resolvers")) {
		t.Error("a DoH tunnel must not show the resolvers")
	}
	if !formHasField(a, tr("editor.doh_url")) {
		t.Error("a DoH tunnel must show the DoH URL")
	}
}

// TestTheEditorKeepsWhatWasTyped covers the rebuild: the values that are
// already on screen must survive a change of the transport.
func TestTheEditorKeepsWhatWasTyped(t *testing.T) {
	a, store := headlessApp(t)
	p := sampleConfig()
	if err := store.SaveProfile(p); err != nil {
		t.Fatalf("save: %v", err)
	}
	a.editProfile(p)

	form := dialogForm(a)
	if form == nil {
		t.Fatal("the dialog has no form")
	}
	// Type into the domain field.
	var domain *widget.Entry
	for _, item := range form.Items {
		if item.Text == tr("editor.domain") {
			domain, _ = item.Widget.(*widget.Entry)
		}
	}
	if domain == nil {
		t.Fatal("the form has no domain field")
	}
	domain.SetText("tunnel.example.org")

	sel := formSelect(t, a, tr("editor.transport"))
	sel.SetSelected("tcp")

	form = dialogForm(a)
	if form == nil {
		t.Fatal("the form is gone after the change")
	}
	for _, item := range form.Items {
		if item.Text != tr("editor.domain") {
			continue
		}
		entry, _ := item.Widget.(*widget.Entry)
		if entry == nil {
			t.Fatal("the domain field is not an entry any more")
		}
		if entry.Text != "tunnel.example.org" {
			t.Errorf("the domain was lost in the rebuild: %q", entry.Text)
		}
	}
}

// TestTheTunnelNameResolvesToTheRightTunnel covers the bug where the editor
// answered "DNSTT" for "DNSTT + SSH": the lookup took the first tunnel whose
// name was a prefix of the label, so picking the SSH variant turned the
// profile into a plain one.
func TestTheTunnelNameResolvesToTheRightTunnel(t *testing.T) {
	cases := []struct {
		label string
		want  string
	}{
		{"DNSTT", model.TunnelDNSTT},
		{"DNSTT + SSH", model.TunnelDNSTTSSH},
		{"NoizDNS", model.TunnelNoizDNS},
		{"NoizDNS + SSH", model.TunnelNoizDNSSSH},
		{"VayDNS", model.TunnelVayDNS},
		{"VayDNS + SSH", model.TunnelVayDNSSSH},
		{"SSH", model.TunnelSSH},
		{"SOCKS5 Proxy", model.TunnelSOCKS5},
		{"DNS over HTTPS", model.TunnelDoH},
	}
	for _, c := range cases {
		id, ok := tunnelIDByName(c.label)
		if !ok {
			t.Errorf("%q was not found at all", c.label)
			continue
		}
		if id != c.want {
			t.Errorf("%q resolved to %q, want %q", c.label, id, c.want)
		}
	}
}

// TestEveryTunnelNameResolvesToItsOwnTunnel walks the whole list: a label
// must never resolve to a different tunnel than the one it names.
func TestEveryTunnelNameResolvesToItsOwnTunnel(t *testing.T) {
	for _, m := range model.Tunnels {
		id, ok := tunnelIDByName(m.Name)
		if !ok {
			t.Errorf("%q was not found at all", m.Name)
			continue
		}
		if id != m.ID {
			t.Errorf("%q resolved to %q, want %q", m.Name, id, m.ID)
		}
	}
}

// TestTheResolverListShowsEveryResolver covers the complaint that a long list
// of resolvers was a black rectangle: the editor now lists them one by one.
func TestTheResolverListShowsEveryResolver(t *testing.T) {
	a, store := headlessApp(t)
	p := sampleConfig()
	p.Resolvers = []model.Resolver{
		{Host: "8.8.8.8", Port: 53},
		{Host: "1.1.1.1", Port: 53},
		{Host: "9.9.9.9", Port: 5353},
	}
	if err := store.SaveProfile(p); err != nil {
		t.Fatalf("save: %v", err)
	}
	a.editProfile(p)

	form := dialogForm(a)
	if form == nil {
		t.Fatal("the dialog has no form")
	}
	rows := 0
	for _, item := range form.Items {
		if item.Text != tr("editor.resolvers") {
			continue
		}
		walkContainers(item.Widget, func(o fyne.CanvasObject) {
			if _, ok := o.(*canvas.Text); ok {
				rows++
			}
		})
	}
	if rows != len(p.Resolvers) {
		t.Errorf("the list shows %d resolvers, want %d", rows, len(p.Resolvers))
	}
}
