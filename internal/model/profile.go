// Package model holds the SlipNet profile data model and its wire format.
//
// The data model is intentionally field-compatible with the Android client
// (app.slipnet.domain.model.ServerProfile) so that a `slipnet://` config
// exported from a phone can be imported on the desktop and vice versa.
package model

import (
	"fmt"
	"net"
	"strconv"
	"strings"
)

// ConfigVersion is the slipnet:// schema version this build writes.
// Position-for-position it matches ConfigExporter.VERSION of the Android app.
const ConfigVersion = "v30"

// Tunnel type identifiers as they appear in field 1 of a slipnet:// config.
const (
	TunnelDNSTT       = "dnstt"
	TunnelDNSTTSSH    = "dnstt_ssh"
	TunnelNoizDNS     = "sayedns"
	TunnelNoizDNSSSH  = "sayedns_ssh"
	TunnelVayDNS      = "vaydns"
	TunnelVayDNSSSH   = "vaydns_ssh"
	TunnelSSH         = "ssh"
	TunnelSOCKS5      = "socks5"
	TunnelDoH         = "doh"
	TunnelSlipstream  = "slipstream"
	TunnelSlipstreamS = "slipstream_ssh"
	TunnelNaive       = "naive"
	TunnelNaiveSSH    = "naive_ssh"
	TunnelTor         = "snowflake"
	TunnelVLESS       = "vless"
	TunnelSoar        = "soar"
	TunnelSoarSSH     = "soar_ssh"
)

// TunnelKind groups tunnel types by the engine path that serves them.
type TunnelKind int

const (
	// KindDNSTunnel carries traffic inside DNS queries (dnstt/noizdns/vaydns).
	KindDNSTunnel TunnelKind = iota
	// KindSSH connects to an SSH server over a plain or wrapped TCP stream.
	KindSSH
	// KindSOCKS forwards to a remote SOCKS5 proxy.
	KindSOCKS
	// KindDoH is DNS-only encryption, no TCP relay.
	KindDoH
	// KindUnavailable needs a core that is not available on desktop yet.
	KindUnavailable
)

// TunnelMeta describes one entry of the tunnel-type catalogue.
type TunnelMeta struct {
	ID       string
	Name     string
	Kind     TunnelKind
	HasSSH   bool // the variant chains SSH inside the tunnel
	Supports bool // implemented by the desktop engine
	Blurb    string
}

// Tunnels is the ordered catalogue shown by the profile editor. The order and
// the display names follow the Android "Select tunnel type" screen.
var Tunnels = []TunnelMeta{
	{ID: TunnelDNSTT, Name: "DNSTT", Kind: KindDNSTunnel, Supports: true,
		Blurb: "DNS tunneling over KCP + Noise. Stable, the recommended default."},
	{ID: TunnelDNSTTSSH, Name: "DNSTT + SSH", Kind: KindDNSTunnel, HasSSH: true, Supports: true,
		Blurb: "DNSTT carrying SSH for an extra encryption layer and zero DNS leaks."},
	{ID: TunnelNoizDNS, Name: "NoizDNS", Kind: KindDNSTunnel, Supports: true,
		Blurb: "DPI-resistant DNS tunneling with cover traffic and jitter."},
	{ID: TunnelNoizDNSSSH, Name: "NoizDNS + SSH", Kind: KindDNSTunnel, HasSSH: true, Supports: true,
		Blurb: "NoizDNS with SSH chaining."},
	{ID: TunnelVayDNS, Name: "VayDNS", Kind: KindDNSTunnel, Supports: true,
		Blurb: "Optimized wire format with configurable record type, QNAME and rate limits."},
	{ID: TunnelVayDNSSSH, Name: "VayDNS + SSH", Kind: KindDNSTunnel, HasSSH: true, Supports: true,
		Blurb: "VayDNS with SSH chaining."},
	{ID: TunnelSSH, Name: "SSH", Kind: KindSSH, Supports: true,
		Blurb: "Standalone SSH tunnel, optionally wrapped in TLS, WebSocket or HTTP CONNECT."},
	{ID: TunnelSOCKS5, Name: "SOCKS5 Proxy", Kind: KindSOCKS, Supports: true,
		Blurb: "Chain to a remote SOCKS5 proxy (reachable through SSH port forwarding)."},
	{ID: TunnelDoH, Name: "DNS over HTTPS", Kind: KindDoH, Supports: true,
		Blurb: "Encrypt DNS only (RFC 8484). Other traffic is not proxied."},
	{ID: TunnelSlipstream, Name: "Slipstream", Kind: KindUnavailable,
		Blurb: "QUIC tunnel. Needs the Rust slipstream core — not built for desktop yet."},
	{ID: TunnelSlipstreamS, Name: "Slipstream + SSH", Kind: KindUnavailable, HasSSH: true,
		Blurb: "Slipstream with SSH chaining. Needs the Rust core."},
	{ID: TunnelNaive, Name: "NaiveProxy", Kind: KindUnavailable,
		Blurb: "Needs the NaïveProxy Chromium core — not built for desktop yet."},
	{ID: TunnelNaiveSSH, Name: "NaiveProxy + SSH", Kind: KindUnavailable, HasSSH: true,
		Blurb: "NaiveProxy with SSH chaining. Needs the native core."},
	{ID: TunnelTor, Name: "Tor", Kind: KindUnavailable,
		Blurb: "Tor with Snowflake/obfs4 bridges. Needs the Tor core."},
	{ID: TunnelVLESS, Name: "VLESS", Kind: KindUnavailable,
		Blurb: "VLESS over WebSocket with SNI fragmentation. Planned for a later release."},
	{ID: TunnelSoar, Name: "Soar", Kind: KindUnavailable,
		Blurb: "Multi-resolver DNS tunnel. Needs the Soar core."},
	{ID: TunnelSoarSSH, Name: "Soar + SSH", Kind: KindUnavailable, HasSSH: true,
		Blurb: "Soar with SSH chaining. Needs the Soar core."},
}

// TunnelByID returns the catalogue entry for id, or a zero value.
func TunnelByID(id string) (TunnelMeta, bool) {
	for _, t := range Tunnels {
		if t.ID == id {
			return t, true
		}
	}
	return TunnelMeta{}, false
}

// Resolver is one DNS resolver used to carry tunnel packets.
type Resolver struct {
	Host          string `json:"host"`
	Port          int    `json:"port"`
	Authoritative bool   `json:"authoritative,omitempty"`
}

func (r Resolver) String() string {
	port := r.Port
	if port == 0 {
		port = 53
	}
	// JoinHostPort brackets an IPv6 literal. Plain concatenation produced
	// "2001:4860:4860::8888:53", which every dialer and SplitHostPort reader
	// resolves to the wrong address.
	return net.JoinHostPort(r.Host, strconv.Itoa(port))
}

// Addr returns host:port with the default DNS port filled in.
func (r Resolver) Addr() string { return r.String() }

// Wire renders the resolver in the slipnet:// triple form host:port:auth.
func (r Resolver) Wire() string {
	port := r.Port
	if port == 0 {
		port = 53
	}
	auth := "0"
	if r.Authoritative {
		auth = "1"
	}
	host := r.Host
	if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") {
		// An IPv6 host is full of the colons that separate the fields, so it has
		// to be bracketed or "2001:4860::8888:53:1" cannot be split again.
		host = "[" + host + "]"
	}
	return fmt.Sprintf("%s:%d:%s", host, port, auth)
}

// Display writes the resolver the way a person would type it: the port only
// when it is not the default one and the authoritative flag only when it is
// set. The canonical wire form ends every entry in ":53:0", which says
// nothing and made the resolver box unreadable.
//
// An IPv6 host is bracketed, and that is what keeps a list of them readable:
// without the brackets the colons of the address would swallow the entry that
// follows it.
func (r Resolver) Display() string {
	host := strings.TrimSpace(r.Host)
	if host == "" {
		return ""
	}
	if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") {
		host = "[" + host + "]"
	}
	port := r.Port
	if port == 0 {
		port = 53
	}
	if r.Authoritative {
		return fmt.Sprintf("%s:%d:1", host, port)
	}
	if port == 53 {
		return host
	}
	return fmt.Sprintf("%s:%d", host, port)
}

// DisplayResolvers renders a list of resolvers the way the interface shows it.
func DisplayResolvers(rs []Resolver) string {
	parts := make([]string, 0, len(rs))
	for _, r := range rs {
		if s := r.Display(); s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, ",")
}

// ParseResolverEntry reads one resolver entry: the host, the port it names
// and the authoritative flag.
//
// The second result reports whether the entry named a port at all, which
// matters: an entry without a port means the transport default, which is 853
// for DNS over TLS and not 53.
func ParseResolverEntry(part string) (Resolver, bool) {
	host, rest := splitResolverHost(strings.TrimSpace(part))
	r := Resolver{Host: strings.TrimSpace(host)}
	if len(rest) > 0 {
		if p, err := strconv.Atoi(strings.TrimSpace(rest[0])); err == nil {
			r.Port = p
		}
	}
	if len(rest) > 1 {
		r.Authoritative = strings.TrimSpace(rest[1]) == "1"
	}
	return r, len(rest) > 0
}

// ParseResolverList reads a free-form list of resolvers: one per line, or
// separated by commas, spaces or semicolons. Blank entries and "#" comments
// are skipped.
//
// This is what the interface reads: a person types "8.8.8.8" and gets back
// one resolver, not three.
func ParseResolverList(text string) []Resolver {
	var out []Resolver
	for _, line := range strings.Split(text, "\n") {
		if i := strings.IndexByte(line, '#'); i >= 0 {
			line = line[:i]
		}
		for _, chunk := range strings.FieldsFunc(line, func(r rune) bool {
			return r == ',' || r == ' ' || r == '\t' || r == '\r' || r == ';'
		}) {
			chunk = strings.TrimSpace(chunk)
			if chunk == "" {
				continue
			}
			r, _ := ParseResolverEntry(chunk)
			if r.Host == "" {
				continue
			}
			if r.Port == 0 {
				r.Port = 53
			}
			out = append(out, r)
		}
	}
	return out
}

// ParseResolvers reads the "host:port:auth,host:port:auth" form. The port and
// the authoritative flag are optional.
func ParseResolvers(s string) []Resolver {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	var out []Resolver
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		r, _ := ParseResolverEntry(part)
		if r.Host == "" {
			continue
		}
		if r.Port == 0 {
			r.Port = 53
		}
		out = append(out, r)
	}
	return out
}

// splitResolverHost splits one resolver entry into its host and the trailing
// port and authoritative-flag fields.
//
// Reading this left to right is ambiguous, because an IPv6 address is itself
// colon separated and a compressed one ("2001:4860:4860::8888:53") is even a
// valid address if you stop in the wrong place. So the optional fields are
// peeled from the right and what remains must parse as an IP address; our own
// Wire form additionally brackets the host, which needs no guessing at all.
func splitResolverHost(part string) (host string, rest []string) {
	if strings.HasPrefix(part, "[") {
		if i := strings.Index(part, "]"); i > 0 {
			tail := strings.TrimPrefix(part[i+1:], ":")
			if tail == "" {
				return part[1:i], nil
			}
			return part[1:i], strings.Split(tail, ":")
		}
	}
	if net.ParseIP(part) != nil {
		return part, nil
	}
	fields := strings.Split(part, ":")
	if len(fields) < 2 {
		return part, nil
	}
	last := strings.TrimSpace(fields[len(fields)-1])
	if (last == "0" || last == "1") && len(fields) >= 3 {
		rest = append(rest, last)
		fields = fields[:len(fields)-1]
	}
	if len(fields) >= 2 {
		candidate := strings.TrimSpace(strings.Join(fields[:len(fields)-1], ":"))
		if net.ParseIP(candidate) != nil {
			if _, err := strconv.Atoi(strings.TrimSpace(fields[len(fields)-1])); err == nil {
				return candidate, append([]string{fields[len(fields)-1]}, rest...)
			}
		}
	}
	return strings.TrimSpace(fields[0]), append(fields[1:], rest...)
}

// PoolResolvers parses the shared resolver pool into resolvers.
//
// One entry per line, the way the pool box is written, with blank lines and "#"
// comments skipped; a line may still hold a comma-separated list. Joining every
// line with "," instead would let a comment turn into an entry and let one
// unbracketed IPv6 address swallow the port and flag of the next line, because
// "2001:4860:4860::8888:53:1" is itself a valid address.
func (s Settings) PoolResolvers() []Resolver {
	var out []Resolver
	for _, line := range s.ResolverPool {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		out = append(out, ParseResolverList(line)...)
	}
	return out
}

// MergeResolvers appends extra to base, dropping any resolver whose host and port
// are already listed, and keeps at most limit entries (limit <= 0 means no cap).
// Profiles use it to adopt the pool without ending up with the same public
// resolver three times.
func MergeResolvers(base, extra []Resolver, limit int) []Resolver {
	seen := make(map[string]bool, len(base))
	out := make([]Resolver, 0, len(base)+len(extra))
	key := func(r Resolver) string {
		if r.Port == 0 {
			return r.Host + ":53"
		}
		return r.Host + ":" + strconv.Itoa(r.Port)
	}
	for _, r := range base {
		if r.Host == "" || seen[key(r)] {
			continue
		}
		seen[key(r)] = true
		out = append(out, r)
	}
	for _, r := range extra {
		if r.Host == "" || seen[key(r)] {
			continue
		}
		seen[key(r)] = true
		if limit > 0 && len(out) >= limit {
			break
		}
		out = append(out, r)
	}
	return out
}

// RenderResolvers is the inverse of ParseResolvers.
func RenderResolvers(rs []Resolver) string {
	parts := make([]string, 0, len(rs))
	for _, r := range rs {
		parts = append(parts, r.Wire())
	}
	return strings.Join(parts, ",")
}

// Profile is a server configuration. Field names and defaults mirror the
// Android Room entity so imports keep their meaning.
type Profile struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
	Tunnel  string `json:"tunnelType"`
	Domain  string `json:"domain"`
	Resolvers []Resolver `json:"resolvers"`
	DefaultResolvers []Resolver `json:"defaultResolvers,omitempty"`
	ResolversHidden  bool   `json:"resolversHidden,omitempty"`

	AuthoritativeMode bool   `json:"authoritativeMode"`
	KeepAliveInterval int    `json:"keepAliveInterval"`
	CongestionControl string `json:"congestionControl"` // bbr | dcubic
	GSOEnabled        bool   `json:"gsoEnabled"`
	ListenPort        int    `json:"tcpListenPort"`
	ListenHost        string `json:"tcpListenHost"`
	SOCKSUser         string `json:"socksUsername,omitempty"`
	SOCKSPass         string `json:"socksPassword,omitempty"`
	SOCKSServerPort   int    `json:"socks5ServerPort"`

	DNSTTPublicKey      string `json:"dnsttPublicKey"`
	DNSTTAuthoritative  bool   `json:"dnsttAuthoritative"`
	NoizStealth         bool   `json:"noizdnsStealth"`
	DNSPayloadSize      int    `json:"dnsPayloadSize"`
	ResolverMode        string `json:"resolverMode"` // fanout | roundrobin
	RRSpreadCount       int    `json:"rrSpreadCount"`
	DNSTransport        string `json:"dnsTransport"` // udp | tcp | dot | doh
	DoHURL              string `json:"dohUrl"`

	SSHEnabled    bool   `json:"sshEnabled"`
	SSHUser       string `json:"sshUsername"`
	SSHPass       string `json:"sshPassword"`
	SSHPort       int    `json:"sshPort"`
	SSHHost       string `json:"sshHost"`
	SSHAuthType   string `json:"sshAuthType"` // password | key
	SSHPrivateKey string `json:"sshPrivateKey"`
	SSHKeyPass    string `json:"sshKeyPassphrase"`

	SSHTlsEnabled     bool   `json:"sshTlsEnabled"`
	SSHTlsSni         string `json:"sshTlsSni"`
	SSHHttpHost       string `json:"sshHttpProxyHost"`
	SSHHttpPort       int    `json:"sshHttpProxyPort"`
	SSHHttpCustomHost string `json:"sshHttpProxyCustomHost"`
	SSHWsEnabled      bool   `json:"sshWsEnabled"`
	SSHWsPath         string `json:"sshWsPath"`
	SSHWsUseTls       bool   `json:"sshWsUseTls"`
	SSHWsCustomHost   string `json:"sshWsCustomHost"`
	SSHPayload        string `json:"sshPayload"`

	NaivePort     int    `json:"naivePort"`
	NaiveUser     string `json:"naiveUsername"`
	NaivePass     string `json:"naivePassword"`
	TorBridges    string `json:"torBridgeLines"`
	VlessUUID     string `json:"vlessUuid"`
	VlessSecurity string `json:"vlessSecurity"`
	VlessTransport string `json:"vlessTransport"`
	VlessWsPath   string `json:"vlessWsPath"`
	CdnIp         string `json:"cdnIp"`
	CdnPort       int    `json:"cdnPort"`
	VlessSni      string `json:"vlessSni"`

	SniFragmentEnabled  bool   `json:"sniFragmentEnabled"`
	SniFragmentStrategy string `json:"sniFragmentStrategy"`
	SniFragmentDelayMs  int    `json:"sniFragmentDelayMs"`
	SniSpoofTtl         int    `json:"sniSpoofTtl"`
	FakeDecoyHost       string `json:"fakeDecoyHost"`
	TcpMaxSeg           int    `json:"tcpMaxSeg"`
	ChPaddingEnabled    bool   `json:"chPaddingEnabled"`
	WsHeaderObfuscation bool   `json:"wsHeaderObfuscation"`
	WsPaddingEnabled    bool   `json:"wsPaddingEnabled"`

	VayCompat         bool    `json:"vaydnsDnsttCompat"`
	VayRecordType     string  `json:"vaydnsRecordType"`
	VayMaxQnameLen    int     `json:"vaydnsMaxQnameLen"`
	VayRPS            float64 `json:"vaydnsRps"`
	VayIdleTimeout    int     `json:"vaydnsIdleTimeout"`
	VayKeepalive      int     `json:"vaydnsKeepalive"`
	VayUdpTimeout     int     `json:"vaydnsUdpTimeout"`
	VayMaxNumLabels   int     `json:"vaydnsMaxNumLabels"`
	VayClientIDSize   int     `json:"vaydnsClientIdSize"`

	SoarDiscovery      bool   `json:"soarDiscovery"`
	SoarCountry        string `json:"soarCountry"`
	SoarTcpMode        string `json:"soarTcpMode"`
	SoarDiscoveryList  string `json:"soarDiscoveryList"`
	SoarDiscoveryCustom string `json:"soarDiscoveryCustom"`

	IsLocked        bool   `json:"isLocked,omitempty"`
	LockPasswordHash string `json:"lockPasswordHash,omitempty"`
	ExpirationDate  int64  `json:"expirationDate,omitempty"`
	AllowSharing    bool   `json:"allowSharing,omitempty"`
	BoundDeviceID   string `json:"boundDeviceId,omitempty"`

	SortOrder  int   `json:"sortOrder"`
	Pinned     bool  `json:"isPinned"`
	IsActive   bool  `json:"isActive"`
	CreatedAt  int64 `json:"createdAt"`
	UpdatedAt  int64 `json:"updatedAt"`
	LastConnectedAt int64 `json:"lastConnectedAt,omitempty"`

	// SourceURI keeps the untouched config the profile was imported from, so
	// re-exporting a profile that we could not fully parse stays lossless.
	SourceURI string `json:"sourceUri,omitempty"`
}

// NewProfile returns a profile filled with the Android app defaults.
func NewProfile(tunnel string) *Profile {
	now := nowMillis()
	return &Profile{
		ID:                newID(),
		Tunnel:            tunnel,
		KeepAliveInterval: 5000,
		CongestionControl: "bbr",
		ListenPort:        10880,
		ListenHost:        "127.0.0.1",
		SOCKSServerPort:   1080,
		SSHPort:           22,
		SSHHost:           "127.0.0.1",
		SSHAuthType:       "password",
		SSHHttpPort:       8080,
		SSHWsPath:         "/",
		SSHWsUseTls:       true,
		NaivePort:         443,
		DNSTransport:      "udp",
		ResolverMode:      "roundrobin",
		RRSpreadCount:     3,
		NoizStealth:       true,
		VayRecordType:     "txt",
		VayMaxQnameLen:    101,
		VlessSecurity:     "tls",
		VlessTransport:    "ws",
		VlessWsPath:       "/",
		CdnPort:           443,
		SniFragmentEnabled:  true,
		SniFragmentStrategy: "micro",
		SniFragmentDelayMs:  300,
		SniSpoofTtl:         8,
		WsHeaderObfuscation: true,
		SoarTcpMode:         "auto",
		SoarDiscoveryList:   "soar",
		CreatedAt:           now,
		UpdatedAt:           now,
	}
}

// Meta returns the catalogue entry for the profile's tunnel type.
func (p *Profile) Meta() TunnelMeta {
	if m, ok := TunnelByID(p.Tunnel); ok {
		return m
	}
	return TunnelMeta{ID: p.Tunnel, Name: p.Tunnel}
}

// UsesSSH reports whether SSH is chained inside the tunnel.
func (p *Profile) UsesSSH() bool {
	if p.SSHEnabled {
		return true
	}
	switch p.Tunnel {
	case TunnelDNSTTSSH, TunnelNoizDNSSSH, TunnelVayDNSSSH, TunnelSSH,
		TunnelSlipstreamS, TunnelNaiveSSH, TunnelSoarSSH:
		return true
	}
	return false
}

// IsDNSTunnel reports whether the profile uses a DNS-based tunnel.
func (p *Profile) IsDNSTunnel() bool {
	switch p.Tunnel {
	case TunnelDNSTT, TunnelDNSTTSSH, TunnelNoizDNS, TunnelNoizDNSSSH, TunnelVayDNS, TunnelVayDNSSSH:
		return true
	}
	return false
}

// Validate reports the first problem that would keep the profile from
// connecting. Empty string means the profile is usable.
func (p *Profile) Validate() string {
	meta := p.Meta()
	if !meta.Supports {
		return "this tunnel type is not available on desktop yet"
	}
	switch meta.Kind {
	case KindDNSTunnel:
		if strings.TrimSpace(p.Domain) == "" {
			return "tunnel domain is required"
		}
		if strings.TrimSpace(p.DNSTTPublicKey) == "" {
			return "Noise public key is required"
		}
		if len(p.Resolvers) == 0 && p.DNSTransport != "doh" {
			return "at least one DNS resolver is required"
		}
		if p.UsesSSH() && p.SSHUser == "" && p.SSHPrivateKey == "" {
			return "SSH username is required for the +SSH variant"
		}
	case KindSSH:
		if strings.TrimSpace(p.Domain) == "" {
			return "SSH host is required"
		}
		if p.SSHUser == "" && p.SSHPrivateKey == "" {
			return "SSH credentials are required"
		}
	case KindSOCKS:
		if strings.TrimSpace(p.Domain) == "" {
			return "SOCKS5 server address is required"
		}
	case KindDoH:
		if strings.TrimSpace(p.DoHURL) == "" {
			return "DoH server URL is required"
		}
	}
	if p.ListenPort < 0 || p.ListenPort > 65535 {
		return "listen port must be between 0 and 65535"
	}
	return ""
}

// Clone returns a deep copy, used by the editor so cancelling is cheap.
func (p *Profile) Clone() *Profile {
	q := *p
	q.Resolvers = append([]Resolver(nil), p.Resolvers...)
	q.DefaultResolvers = append([]Resolver(nil), p.DefaultResolvers...)
	return &q
}

// SortProfiles orders profiles the way the Android list does: pinned first,
// then by the user-defined sort order, then by name.
func SortProfiles(ps []*Profile) {
	for i := 1; i < len(ps); i++ {
		for j := i; j > 0 && lessProfile(ps[j], ps[j-1]); j-- {
			ps[j], ps[j-1] = ps[j-1], ps[j]
		}
	}
}

func lessProfile(a, b *Profile) bool {
	if a.Pinned != b.Pinned {
		return a.Pinned
	}
	if a.SortOrder != b.SortOrder {
		return a.SortOrder < b.SortOrder
	}
	return strings.ToLower(a.Name) < strings.ToLower(b.Name)
}

// atoi is a lenient integer parse: blank or invalid values give def.
func atoi(s string, def int) int {
	s = strings.TrimSpace(s)
	if s == "" {
		return def
	}
	v, err := strconv.Atoi(s)
	if err != nil {
		return def
	}
	return v
}

func atof(s string, def float64) float64 {
	s = strings.TrimSpace(s)
	if s == "" {
		return def
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return def
	}
	return v
}

func atob(s string) bool  { return strings.TrimSpace(s) == "1" }
func bts(b bool) string   { if b { return "1" }; return "0" }
