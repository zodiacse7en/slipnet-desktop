package model

import (
	"errors"
	"strings"
	"testing"
)

// wireProfile fills in one field of every group the v30 payload carries, so a
// regression in the encoder or the field order shows up immediately.
func wireProfile() *Profile {
	p := NewProfile(TunnelDNSTT)
	p.Name = "Berlin lab"
	p.Domain = "t.example.org"
	p.DNSTTPublicKey = "hRwwRZld8MH3taKZ7G0cPUL2tIwVXvDfPJU1fM2HmqM="
	p.Resolvers = []Resolver{
		{Host: "8.8.8.8", Port: 53},
		{Host: "1.1.1.1", Port: 5353, Authoritative: true},
	}
	p.DNSTransport = "dot"
	p.DoHURL = "https://dns.example/dns-query"
	p.AuthoritativeMode = true
	p.KeepAliveInterval = 22
	p.CongestionControl = "dcubic"
	p.GSOEnabled = false
	p.ListenPort = 10899
	p.ListenHost = "127.0.0.1"
	p.SOCKSUser = "socks-user"
	p.SOCKSPass = "socks-pass"
	p.SSHEnabled = true
	p.SSHUser = "root"
	p.SSHPass = "hunter2"
	p.SSHHost = "10.0.0.5"
	p.SSHPort = 2222
	p.SSHAuthType = "password"
	p.SSHPrivateKey = "-----BEGIN KEY-----\nabc\n-----END KEY-----"
	p.SSHKeyPass = "key-pass"
	p.SSHTlsEnabled = true
	p.SSHTlsSni = "www.microsoft.com"
	p.SSHWsEnabled = true
	p.SSHWsPath = "/ws"
	p.SSHWsUseTls = true
	p.SSHWsCustomHost = "cdn.example.com"
	p.SSHHttpHost = "127.0.0.1"
	p.SSHHttpPort = 8118
	p.SSHHttpCustomHost = "proxy.example.com"
	p.SSHPayload = "GET / HTTP/1.1\r\nHost: x\r\n\r\n"
	p.DNSPayloadSize = 1200
	p.ResolverMode = "fanout"
	p.RRSpreadCount = 3
	p.NoizStealth = true
	p.VayCompat = true
	p.VayRecordType = "cname"
	p.VayMaxQnameLen = 120
	p.VayRPS = 4.5
	p.VayMaxNumLabels = 6
	p.VayClientIDSize = 4
	p.VayUdpTimeout = 30
	p.VayIdleTimeout = 60
	p.VayKeepalive = 15
	p.ExpirationDate = 1893456000000
	p.Pinned = true
	return p
}

func TestURIRoundTrip(t *testing.T) {
	p := wireProfile()
	uri := URI(p)
	if !strings.HasPrefix(uri, "slipnet://") {
		t.Fatalf("expected a slipnet:// scheme, got %q", first(uri, 40))
	}

	q, err := ParseURI(uri)
	if err != nil {
		t.Fatalf("ParseURI: %v", err)
	}

	checks := []struct {
		field string
		want  any
		got   any
	}{
		{"Tunnel", p.Tunnel, q.Tunnel},
		{"Name", p.Name, q.Name},
		{"Domain", p.Domain, q.Domain},
		{"Resolvers", RenderResolvers(p.Resolvers), RenderResolvers(q.Resolvers)},
		{"DNSTransport", p.DNSTransport, q.DNSTransport},
		{"DoHURL", p.DoHURL, q.DoHURL},
		{"DNSTTPublicKey", p.DNSTTPublicKey, q.DNSTTPublicKey},
		{"AuthoritativeMode", p.AuthoritativeMode, q.AuthoritativeMode},
		{"KeepAliveInterval", p.KeepAliveInterval, q.KeepAliveInterval},
		{"CongestionControl", p.CongestionControl, q.CongestionControl},
		{"GSOEnabled", p.GSOEnabled, q.GSOEnabled},
		{"ListenPort", p.ListenPort, q.ListenPort},
		{"ListenHost", p.ListenHost, q.ListenHost},
		{"SOCKSUser", p.SOCKSUser, q.SOCKSUser},
		{"SOCKSPass", p.SOCKSPass, q.SOCKSPass},
		{"UsesSSH", p.UsesSSH(), q.UsesSSH()},
		{"SSHUser", p.SSHUser, q.SSHUser},
		{"SSHPass", p.SSHPass, q.SSHPass},
		{"SSHHost", p.SSHHost, q.SSHHost},
		{"SSHPort", p.SSHPort, q.SSHPort},
		{"SSHAuthType", p.SSHAuthType, q.SSHAuthType},
		{"SSHPrivateKey", p.SSHPrivateKey, q.SSHPrivateKey},
		{"SSHKeyPass", p.SSHKeyPass, q.SSHKeyPass},
		{"SSHTlsEnabled", p.SSHTlsEnabled, q.SSHTlsEnabled},
		{"SSHTlsSni", p.SSHTlsSni, q.SSHTlsSni},
		{"SSHWsEnabled", p.SSHWsEnabled, q.SSHWsEnabled},
		{"SSHWsPath", p.SSHWsPath, q.SSHWsPath},
		{"SSHWsUseTls", p.SSHWsUseTls, q.SSHWsUseTls},
		{"SSHWsCustomHost", p.SSHWsCustomHost, q.SSHWsCustomHost},
		{"SSHHttpHost", p.SSHHttpHost, q.SSHHttpHost},
		{"SSHHttpPort", p.SSHHttpPort, q.SSHHttpPort},
		{"SSHHttpCustomHost", p.SSHHttpCustomHost, q.SSHHttpCustomHost},
		{"SSHPayload", p.SSHPayload, q.SSHPayload},
		{"DNSPayloadSize", p.DNSPayloadSize, q.DNSPayloadSize},
		{"ResolverMode", p.ResolverMode, q.ResolverMode},
		{"RRSpreadCount", p.RRSpreadCount, q.RRSpreadCount},
		{"NoizStealth", p.NoizStealth, q.NoizStealth},
		{"VayCompat", p.VayCompat, q.VayCompat},
		{"VayRecordType", p.VayRecordType, q.VayRecordType},
		{"VayMaxQnameLen", p.VayMaxQnameLen, q.VayMaxQnameLen},
		{"VayRPS", p.VayRPS, q.VayRPS},
		{"VayMaxNumLabels", p.VayMaxNumLabels, q.VayMaxNumLabels},
		{"VayClientIDSize", p.VayClientIDSize, q.VayClientIDSize},
		{"ExpirationDate", p.ExpirationDate, q.ExpirationDate},
	}
	for _, c := range checks {
		if c.want != c.got {
			t.Errorf("%s: round-trip gave %v, want %v", c.field, c.got, c.want)
		}
	}
	// Pinned is deliberately not part of the URI. The positional v30 layout is
	// mirrored field-for-field from the Android ConfigExporter, and pinning is
	// local list state, so inventing a trailing field would produce a config the
	// phone cannot read. An import therefore always starts unpinned.
	if q.Pinned {
		t.Error("Pinned: a config link must not carry local list state")
	}
}

func TestURISanitisesSeparator(t *testing.T) {
	// '|' separates fields on the wire, so it must never survive into a value.
	p := NewProfile(TunnelDNSTT)
	p.Name = "a|b|c"
	p.Domain = "x.example.com"
	uri := URI(p)
	q, err := ParseURI(uri)
	if err != nil {
		t.Fatalf("ParseURI: %v", err)
	}
	if strings.Contains(q.Name, "|") {
		t.Fatalf("separator survived: %q", q.Name)
	}
	if q.Domain != "x.example.com" {
		t.Fatalf("the shift corrupted later fields: %q", q.Domain)
	}
}

func TestParseURIRejects(t *testing.T) {
	if _, err := ParseURI("slipnet-enc://QUJDRA=="); !errors.Is(err, ErrEncrypted) {
		t.Errorf("encrypted config: got %v, want ErrEncrypted", err)
	}
	if _, err := ParseURI("not-a-config-at-all"); err == nil {
		t.Error("expected an error for garbage input")
	}
	if _, err := ParseURI("slipnet:" + strings.Repeat("A", 24)); err == nil {
		t.Error("expected an error for a scheme without slashes")
	}
}

func TestParseVLESS(t *testing.T) {
	uri := "vless://1b3f6b1a-2c0d-4e5f-9a8b-7c6d5e4f3a2b@203.0.113.9:443" +
		"?encryption=none&security=tls&type=ws&path=%2Fws&sni=t.example.com#berlin"
	p, err := ParseURI(uri)
	if err != nil {
		t.Fatalf("ParseURI(vless): %v", err)
	}
	if p.VlessUUID != "1b3f6b1a-2c0d-4e5f-9a8b-7c6d5e4f3a2b" {
		t.Errorf("uuid: %q", p.VlessUUID)
	}
	if p.CdnIp != "203.0.113.9" || p.CdnPort != 443 {
		t.Errorf("address: %s:%d", p.CdnIp, p.CdnPort)
	}
	if p.VlessTransport != "ws" || p.VlessWsPath != "/ws" {
		t.Errorf("transport: %q %q", p.VlessTransport, p.VlessWsPath)
	}
	if p.VlessSni != "t.example.com" {
		t.Errorf("sni: %q", p.VlessSni)
	}
	if p.Name != "berlin" {
		t.Errorf("name from fragment: %q", p.Name)
	}
	// An unsupported cipher must be refused rather than silently ignored.
	if _, err := ParseURI("vless://uuid@127.0.0.1:443?encryption=aes-128-gcm"); err == nil {
		t.Error("expected an error for vless encryption=none")
	}
}

func TestResolverCodec(t *testing.T) {
	rs := []Resolver{
		{Host: "8.8.8.8", Port: 53},
		{Host: "2001:4860:4860::8888", Port: 53, Authoritative: true},
		{Host: "1.1.1.1", Port: 5353},
	}
	text := RenderResolvers(rs)
	back := ParseResolvers(text)
	if len(back) != len(rs) {
		t.Fatalf("%q decoded to %d resolvers, want %d", text, len(back), len(rs))
	}
	for i := range rs {
		if back[i].Host != rs[i].Host || back[i].Port != rs[i].Port || back[i].Authoritative != rs[i].Authoritative {
			t.Errorf("resolver %d: got %+v want %+v (from %q)", i, back[i], rs[i], text)
		}
	}
}

func TestStoreRoundTrip(t *testing.T) {
	dir := t.TempDir()
	store, err := OpenStore(dir)
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	p := wireProfile()
	if err := store.SaveProfile(p); err != nil {
		t.Fatalf("SaveProfile: %v", err)
	}
	if got := store.Profiles(); len(got) != 1 {
		t.Fatalf("store holds %d profiles", len(got))
	}
	store.SetActive(p.ID)
	if act := store.ActiveProfile(); act == nil || act.ID != p.ID {
		t.Fatalf("active profile not tracked")
	}

	// A second store reading the same directory sees the same config, and the
	// exported URIs re-import without duplicating.
	reopened, err := OpenStore(dir)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	if len(reopened.Profiles()) != 1 {
		t.Fatalf("reopen saw %d profiles", len(reopened.Profiles()))
	}
	if added, err := reopened.ImportURI(store.ExportURIs()); err == nil && len(added) != 0 {
		t.Errorf("re-importing the same config created %d duplicates", len(added))
	}

	if err := reopened.DeleteProfile(p.ID); err != nil {
		t.Fatalf("DeleteProfile: %v", err)
	}
	if len(reopened.Profiles()) != 0 {
		t.Error("profile survived deletion")
	}
}

func TestSettingsPersistence(t *testing.T) {
	dir := t.TempDir()
	store, err := OpenStore(dir)
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	s := store.Settings()
	s.Theme = "amoled"
	s.Accent = "teal"
	s.Language = "fa"
	s.ProxyPort = 10900
	s.DebugLog = true
	s.WindowSize = [2]int{1280, 800}
	store.SetSettings(s)

	other, err := OpenStore(dir)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	got := other.Settings()
	if got.Theme != "amoled" || got.Accent != "teal" || got.Language != "fa" ||
		got.ProxyPort != 10900 || !got.DebugLog || got.WindowSize != [2]int{1280, 800} {
		t.Fatalf("settings did not survive a restart: %+v", got)
	}
}

func TestTunnelCatalogue(t *testing.T) {
	for _, meta := range Tunnels {
		if meta.ID == "" || meta.Name == "" {
			t.Fatalf("catalogue entry %+v is incomplete", meta)
		}
		if _, ok := TunnelByID(meta.ID); !ok {
			t.Errorf("TunnelByID cannot find %q", meta.ID)
		}
	}
	if _, ok := TunnelByID("no-such-tunnel"); ok {
		t.Error("unknown tunnel resolved")
	}
	if !NewProfile(TunnelDNSTT).Meta().Supports {
		t.Error("DNSTT must be supported")
	}
	if NewProfile(TunnelSoar).Meta().Supports {
		t.Error("Soar is not implemented on desktop yet")
	}
}
