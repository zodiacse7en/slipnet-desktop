package gui

import (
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
	"github.com/zodiacse7en/slipnet-desktop/internal/scanner"
)

// field couples a widget with the function that copies its value into the
// profile. The editor applies the whole list on save, so a cancelled dialog
// never writes anything back. Display-only fields (a section heading, a note)
// carry no function to apply; applyFields skips those.
type field struct {
	item  *widget.FormItem
	apply func()
}

// editor builds the profile form for one kind of tunnel.
type editor struct {
	app  *App
	p    *model.Profile
	opts []field
}

func (e *editor) text(label string, get func() string, set func(string)) {
	entry := widget.NewEntry()
	entry.SetText(get())
	e.opts = append(e.opts, field{
		item:  widget.NewFormItem(label, entry),
		apply: func() { set(strings.TrimSpace(entry.Text)) },
	})
}

func (e *editor) num(label string, get func() int, set func(int)) {
	entry := widget.NewEntry()
	entry.SetText(strconv.Itoa(get()))
	e.opts = append(e.opts, field{
		item: widget.NewFormItem(label, entry),
		apply: func() {
			v, err := strconv.Atoi(strings.TrimSpace(entry.Text))
			if err != nil {
				return
			}
			set(v)
		},
	})
}

func (e *editor) real(label string, get func() float64, set func(float64)) {
	entry := widget.NewEntry()
	entry.SetText(strconv.FormatFloat(get(), 'g', -1, 64))
	e.opts = append(e.opts, field{
		item: widget.NewFormItem(label, entry),
		apply: func() {
			v, err := strconv.ParseFloat(strings.TrimSpace(entry.Text), 64)
			if err != nil {
				return
			}
			set(v)
		},
	})
}

func (e *editor) check(label string, get func() bool, set func(bool)) {
	c := widget.NewCheck("", nil)
	c.Checked = get()
	c.Refresh()
	e.opts = append(e.opts, field{
		item:  widget.NewFormItem(label, c),
		apply: func() { set(c.Checked) },
	})
}

func (e *editor) choice(label string, options []string, get func() string, set func(string)) {
	sel := widget.NewSelect(options, nil)
	if cur := get(); cur != "" {
		sel.SetSelected(cur)
	}
	e.opts = append(e.opts, field{
		item:  widget.NewFormItem(label, sel),
		apply: func() { if sel.Selected != "" { set(sel.Selected) } },
	})
}

func (e *editor) multi(label string, rows int, get func() string, set func(string)) {
	entry := widget.NewMultiLineEntry()
	entry.SetText(get())
	entry.SetMinRowsVisible(rows)
	e.opts = append(e.opts, field{
		item:  widget.NewFormItem(label, entry),
		apply: func() { set(entry.Text) },
	})
}

func (e *editor) section(title string) {
	t := sectionTitle(e.app.palette(), title)
	e.opts = append(e.opts, field{item: widget.NewFormItem("", t), apply: func() {}})
}

func (e *editor) info(text string) {
	l := widget.NewLabel(text)
	l.Wrapping = fyne.TextWrapWord
	l.Importance = widget.LowImportance
	e.opts = append(e.opts, field{item: widget.NewFormItem("", l), apply: func() {}})
}

// editProfile opens (or reopens) the profile form.
func (a *App) editProfile(p *model.Profile) { a.editProfileNotice(p, "") }

// editProfileNotice reopens the form pre-filled with a warning. The profile keeps
// its edits, so the user fixes the complaint instead of retyping the config.
func (a *App) editProfileNotice(p *model.Profile, warn string) {
	pal := a.palette()
	isNew := p == nil
	if isNew {
		p = model.NewProfile(model.TunnelDNSTT)
	} else {
		p = p.Clone()
	}

	// A different tunnel kind needs a different set of sections, so the choice is
	// only recorded here and applied after the form is submitted. Doing it inside
	// the field setter was wrong twice over: Fyne hides the dialog before the
	// callback runs, so the second Hide released the window out from under the
	// widgets the rest of applyFields was still reading, and the application
	// crashed on save.
	var switchTo string

	e := &editor{app: a, p: p}
	e.section(tr("editor.section_basic"))
	e.text(tr("editor.name"), func() string { return p.Name }, func(v string) { p.Name = v })
	e.choice(tr("editor.tunnel"), tunnelNames(), func() string { return p.Meta().Name }, func(v string) {
		id, ok := tunnelIDByName(v)
		if !ok || id == p.Tunnel {
			return
		}
		switchTo = id
	})
	e.text(tr("editor.domain"), func() string { return p.Domain }, func(v string) { p.Domain = v })
	if !p.Meta().Supports {
		e.info(tr("editor.not_supported"))
	}

	switch p.Meta().Kind {
	case model.KindDNSTunnel:
		e.text(tr("editor.pubkey"), func() string { return p.DNSTTPublicKey }, func(v string) { p.DNSTTPublicKey = v })
		e.resolverField(p)
		e.section(tr("editor.section_dns"))
		e.choice(tr("editor.transport"), []string{"udp", "tcp", "dot", "doh"}, func() string { return p.DNSTransport }, func(v string) { p.DNSTransport = v })
		e.text(tr("editor.doh_url"), func() string { return p.DoHURL }, func(v string) { p.DoHURL = v })
		e.check(tr("editor.authoritative"), func() bool { return p.AuthoritativeMode }, func(v bool) { p.AuthoritativeMode = v })
		if p.Tunnel == model.TunnelNoizDNS || p.Tunnel == model.TunnelNoizDNSSSH {
			e.check(tr("editor.stealth"), func() bool { return p.NoizStealth }, func(v bool) { p.NoizStealth = v })
		}
		e.num(tr("editor.payload_size"), func() int { return p.DNSPayloadSize }, func(v int) { p.DNSPayloadSize = v })
		e.choice(tr("editor.resolver_mode"), []string{"roundrobin", "fanout"}, func() string { return p.ResolverMode }, func(v string) { p.ResolverMode = v })
		e.num(tr("editor.spread"), func() int { return p.RRSpreadCount }, func(v int) { p.RRSpreadCount = v })
		e.check(tr("editor.gso"), func() bool { return p.GSOEnabled }, func(v bool) { p.GSOEnabled = v })
		e.choice(tr("editor.cc"), []string{"bbr", "dcubic"}, func() string { return p.CongestionControl }, func(v string) { p.CongestionControl = v })
		e.num(tr("editor.keepalive"), func() int { return p.KeepAliveInterval }, func(v int) { p.KeepAliveInterval = v })
		if p.Tunnel == model.TunnelVayDNS || p.Tunnel == model.TunnelVayDNSSSH {
			e.section(tr("editor.section_vaydns"))
			e.check(tr("editor.vay_compat"), func() bool { return p.VayCompat }, func(v bool) { p.VayCompat = v })
			e.choice(tr("editor.vay_record"), []string{"txt", "cname", "a", "aaaa", "mx", "ns", "srv", "null", "caa"},
				func() string { return p.VayRecordType }, func(v string) { p.VayRecordType = v })
			e.num(tr("editor.vay_qname"), func() int { return p.VayMaxQnameLen }, func(v int) { p.VayMaxQnameLen = v })
			e.real(tr("editor.vay_rps"), func() float64 { return p.VayRPS }, func(v float64) { p.VayRPS = v })
			e.num(tr("editor.vay_labels"), func() int { return p.VayMaxNumLabels }, func(v int) { p.VayMaxNumLabels = v })
			e.num(tr("editor.vay_clientid"), func() int { return p.VayClientIDSize }, func(v int) { p.VayClientIDSize = v })
			e.num(tr("editor.vay_udp_timeout"), func() int { return p.VayUdpTimeout }, func(v int) { p.VayUdpTimeout = v })
			e.num(tr("editor.vay_idle"), func() int { return p.VayIdleTimeout }, func(v int) { p.VayIdleTimeout = v })
			e.num(tr("editor.vay_keepalive"), func() int { return p.VayKeepalive }, func(v int) { p.VayKeepalive = v })
		}
	case model.KindSSH:
		e.info(tr("editor.info_ssh"))
	case model.KindSOCKS:
		e.info(tr("editor.info_socks"))
	case model.KindDoH:
		e.text(tr("editor.doh_url"), func() string { return p.DoHURL }, func(v string) { p.DoHURL = v })
		e.info(tr("editor.info_doh"))
	default:
		e.info(tr("editor.not_supported"))
	}

	if p.Meta().Kind == model.KindDNSTunnel || p.Meta().Kind == model.KindSSH || p.Meta().Kind == model.KindSOCKS {
		if p.Meta().Kind == model.KindDNSTunnel {
			e.section(tr("editor.section_ssh"))
			e.check(tr("editor.ssh_enabled"), func() bool { return p.UsesSSH() }, func(v bool) {
				p.SSHEnabled = v
				if v && !p.Meta().HasSSH {
					if sshVariant, ok := sshPair(p.Tunnel); ok {
						p.Tunnel = sshVariant
					}
				} else if !v && p.Meta().HasSSH {
					if plain, ok := plainPair(p.Tunnel); ok {
						p.Tunnel = plain
					}
				}
			})
		}
		if p.UsesSSH() {
			e.text(tr("editor.ssh_user"), func() string { return p.SSHUser }, func(v string) { p.SSHUser = v })
			e.password(tr("editor.ssh_pass"), func() string { return p.SSHPass }, func(v string) { p.SSHPass = v })
			e.text(tr("editor.ssh_host"), func() string { return p.SSHHost }, func(v string) { p.SSHHost = v })
			e.num(tr("editor.ssh_port"), func() int { return p.SSHPort }, func(v int) { p.SSHPort = v })
			e.choice(tr("editor.ssh_auth_type"), []string{"password", "key"}, func() string { return p.SSHAuthType }, func(v string) { p.SSHAuthType = v })
			e.multi(tr("editor.ssh_key"), 5, func() string { return p.SSHPrivateKey }, func(v string) { p.SSHPrivateKey = v })
			e.password(tr("editor.ssh_key_pass"), func() string { return p.SSHKeyPass }, func(v string) { p.SSHKeyPass = v })

			e.section(tr("editor.section_ssh_transport"))
			e.check(tr("editor.ssh_tls"), func() bool { return p.SSHTlsEnabled }, func(v bool) { p.SSHTlsEnabled = v })
			e.text(tr("editor.ssh_tls_sni"), func() string { return p.SSHTlsSni }, func(v string) { p.SSHTlsSni = v })
			e.check(tr("editor.ssh_ws"), func() bool { return p.SSHWsEnabled }, func(v bool) { p.SSHWsEnabled = v })
			e.text(tr("editor.ssh_ws_path"), func() string { return p.SSHWsPath }, func(v string) { p.SSHWsPath = v })
			e.check(tr("editor.ssh_ws_tls"), func() bool { return p.SSHWsUseTls }, func(v bool) { p.SSHWsUseTls = v })
			e.text(tr("editor.ssh_ws_host"), func() string { return p.SSHWsCustomHost }, func(v string) { p.SSHWsCustomHost = v })
			e.text(tr("editor.ssh_http"), func() string { return p.SSHHttpHost }, func(v string) { p.SSHHttpHost = v })
			e.num(tr("editor.ssh_http_port"), func() int { return p.SSHHttpPort }, func(v int) { p.SSHHttpPort = v })
			e.text(tr("editor.ssh_http_host_hdr"), func() string { return p.SSHHttpCustomHost }, func(v string) { p.SSHHttpCustomHost = v })
			e.multi(tr("editor.ssh_payload"), 3, func() string { return p.SSHPayload }, func(v string) { p.SSHPayload = v })
		}
	}

	if p.Tunnel == model.TunnelSOCKS5 || p.Meta().Kind == model.KindDNSTunnel {
		e.section(tr("editor.section_socks"))
		e.text(tr("editor.socks_user"), func() string { return p.SOCKSUser }, func(v string) { p.SOCKSUser = v })
		e.password(tr("editor.socks_pass"), func() string { return p.SOCKSPass }, func(v string) { p.SOCKSPass = v })
		if p.Tunnel == model.TunnelSOCKS5 {
			e.num(tr("editor.socks_server_port"), func() int { return p.SOCKSServerPort }, func(v int) { p.SOCKSServerPort = v })
		}
	}

	e.section(tr("editor.section_proxy"))
	e.text(tr("editor.listen_host"), func() string { return p.ListenHost }, func(v string) { p.ListenHost = v })
	e.num(tr("editor.listen_port"), func() int { return p.ListenPort }, func(v int) { p.ListenPort = v })

	items := make([]*widget.FormItem, 0, len(e.opts))
	for _, f := range e.opts {
		items = append(items, f.item)
	}
	form := widget.NewForm(items...)
	scroll := container.NewVScroll(form)
	scroll.SetMinSize(fyne.NewSize(680, 460))

	notice := canvas.NewText(warn, pal.Warning)
	notice.TextSize = 12
	content := container.NewVBox(container.NewPadded(scroll), container.NewPadded(notice))

	applyFields := func() {
		for _, f := range e.opts {
			// A field without an apply function is a heading or a note. Calling
			// it anyway is a nil function call, which is a crash, and the crash
			// happens on every save because the basic section is always there.
			if f.apply == nil {
				continue
			}
			f.apply()
		}
	}
	title := tr("editor.title_edit")
	if isNew {
		title = tr("editor.title_new")
	}

	d := dialog.NewCustomConfirm(title, tr("editor.save"), tr("editor.cancel"), content, func(ok bool) {
		if !ok {
			return
		}
		applyFields()
		if p.Name == "" {
			p.Name = p.Domain
		}
		if switchTo != "" {
			// The dialog is already closed at this point, so opening a fresh form
			// for the new kind is safe; touching d is not.
			p.Tunnel = switchTo
			if err := a.store.SaveProfile(p); err != nil {
				a.bus.Logf(logx.LevelWarn, "ui", "switching tunnel type: %v", err)
			}
			a.profiles.reload()
			a.editProfileNotice(p, "")
			return
		}
		if msg := p.Validate(); msg != "" {
			if p.Meta().Supports {
				// Still store it: users often add the key later.
				_ = a.store.SaveProfile(p)
				a.profiles.reload()
			}
			// Reopening with the complaint is the only way to show it: the window
			// this callback runs in has already been hidden by Fyne.
			a.editProfileNotice(p, "⚠ "+msg)
			return
		}
		if err := a.store.SaveProfile(p); err != nil {
			a.errorDialog(err)
			return
		}
		a.bus.Logf(logx.LevelInfo, "ui", "saved profile %q", p.Name)
		a.profiles.reload()
	}, a.win)
	d.Resize(fyne.NewSize(760, 620))
	d.Show()
}

// password adds a masked text field.
func (e *editor) password(label string, get func() string, set func(string)) {
	entry := widget.NewPasswordEntry()
	entry.SetText(get())
	e.opts = append(e.opts, field{
		item:  widget.NewFormItem(label, entry),
		apply: func() { set(entry.Text) },
	})
}

// resolverField offers the multi-line resolver editor with a helper button.
func (e *editor) resolverField(p *model.Profile) {
	entry := widget.NewMultiLineEntry()
	entry.SetMinRowsVisible(3)
	entry.SetText(model.RenderResolvers(p.Resolvers))
	entry.SetPlaceHolder("8.8.8.8:53:0,1.1.1.1:53:0")
	btn := widget.NewButtonWithIcon(tr("scanner.builtin"), theme.ViewRefreshIcon(), func() {
		list := scanner.BuiltIn()
		if len(list) > 12 {
			list = list[:12]
		}
		var rs []model.Resolver
		for _, l := range list {
			rs = append(rs, model.Resolver{Host: l, Port: 53})
		}
		entry.SetText(model.RenderResolvers(rs))
	})
	// The pool is the user's own list of resolvers that were found to work, kept on
	// the Scanner page; a new profile should start from it rather than from the
	// built-in public list every time.
	pool := widget.NewButtonWithIcon(tr("scanner.pool_use"), theme.ListIcon(), func() {
		st := e.app.store.Settings()
		extra := st.PoolResolvers()
		if len(extra) == 0 {
			e.app.infoDialog(tr("scanner.pool"), "The pool is empty — scan and save some resolvers first.")
			return
		}
		mine := parseResolverLines(entry.Text)
		// Merged rather than replaced: whatever the profile already had stays first,
		// because an operator who listed an authoritative resolver means it.
		entry.SetText(model.RenderResolvers(model.MergeResolvers(mine, extra, 0)))
	})
	e.opts = append(e.opts, field{
		item: widget.NewFormItem(tr("editor.resolvers"),
			container.NewBorder(nil, nil, nil, container.NewHBox(container.NewPadded(btn), container.NewPadded(pool)), entry)),
		apply: func() {
			p.Resolvers = parseResolverLines(entry.Text)
		},
	})
}

// parseResolverLines accepts commas, spaces or newlines between entries.
func parseResolverLines(text string) []model.Resolver {
	var out []model.Resolver
	for _, chunk := range strings.FieldsFunc(text, func(r rune) bool {
		return r == ',' || r == '\n' || r == '\r' || r == ' ' || r == '\t' || r == ';'
	}) {
		chunk = strings.TrimSpace(chunk)
		if chunk == "" {
			continue
		}
		host, port, auth := chunk, 53, false
		if i := strings.LastIndexByte(chunk, ':'); i > 0 {
			if v, err := strconv.Atoi(chunk[i+1:]); err == nil {
				// Could be port or the authoritative flag: "a.b.c.d:53:1".
				head := chunk[:i]
				if j := strings.LastIndexByte(head, ':'); j > 0 {
					if pv, err2 := strconv.Atoi(head[j+1:]); err2 == nil {
						host = head[:j]
						port = pv
						auth = v == 1
					}
				} else {
					host = head
					port = v
				}
			}
		}
		if host == "" {
			continue
		}
		out = append(out, model.Resolver{Host: host, Port: port, Authoritative: auth})
	}
	return out
}

func tunnelNames() []string {
	out := make([]string, 0, len(model.Tunnels))
	for _, t := range model.Tunnels {
		out = append(out, t.Name)
	}
	return out
}

func tunnelIDByName(name string) (string, bool) {
	name = strings.TrimSpace(name)
	for _, t := range model.Tunnels {
		if t.Name == name || strings.HasPrefix(name, t.Name) {
			return t.ID, true
		}
	}
	return "", false
}

// sshPair maps a plain DNS tunnel to its +SSH sibling.
func sshPair(tunnel string) (string, bool) {
	m := map[string]string{
		model.TunnelDNSTT:      model.TunnelDNSTTSSH,
		model.TunnelNoizDNS:    model.TunnelNoizDNSSSH,
		model.TunnelVayDNS:     model.TunnelVayDNSSSH,
		model.TunnelSlipstream: model.TunnelSlipstreamS,
		model.TunnelNaive:      model.TunnelNaiveSSH,
		model.TunnelSoar:       model.TunnelSoarSSH,
	}
	v, ok := m[tunnel]
	return v, ok
}

// plainPair maps a +SSH tunnel back to its plain sibling.
func plainPair(tunnel string) (string, bool) {
	m := map[string]string{
		model.TunnelDNSTTSSH:    model.TunnelDNSTT,
		model.TunnelNoizDNSSSH:  model.TunnelNoizDNS,
		model.TunnelVayDNSSSH:   model.TunnelVayDNS,
		model.TunnelSlipstreamS: model.TunnelSlipstream,
		model.TunnelNaiveSSH:    model.TunnelNaive,
		model.TunnelSoarSSH:     model.TunnelSoar,
	}
	v, ok := m[tunnel]
	return v, ok
}
