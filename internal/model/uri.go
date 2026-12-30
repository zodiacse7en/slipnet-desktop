package model

import (
	"encoding/base32"
	"encoding/base64"
	"errors"
	"fmt"
	"math/rand"
	"strconv"
	"strings"
	"time"
)

// numFields is the width of a v30 slipnet:// payload. The reader tolerates
// shorter (older) payloads, the writer always emits the full width so that
// positions never drift.
const numFields = 84

const (
	schemeSlipNet = "slipnet://"
	schemeEnc     = "slipnet-enc://"
	schemeVLESS   = "vless://"
	fieldDelim    = "|"
)

// ErrEncrypted is returned for slipnet-enc:// configs, which need the build
// time key that only the official releases carry.
var ErrEncrypted = errors.New("this config is encrypted (slipnet-enc://); the desktop build has no decryption key")

// URI renders the profile as a slipnet:// config identical to ConfigExporter.
func URI(p *Profile) string {
	f := make([]string, numFields)
	for i := range f {
		f[i] = ""
	}
	rs := RenderResolvers(p.Resolvers)
	hidden := RenderResolvers(p.DefaultResolvers)
	if hidden == "" {
		hidden = rs
	}
	set := func(i int, v string) { f[i] = v }
	b64 := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

	set(0, ConfigVersion)
	set(1, p.Tunnel)
	set(2, sanitize(p.Name))
	set(3, sanitize(p.Domain))
	set(4, rs)
	set(5, bts(p.AuthoritativeMode))
	set(6, strconv.Itoa(p.KeepAliveInterval))
	set(7, p.CongestionControl)
	set(8, strconv.Itoa(p.ListenPort))
	set(9, sanitize(p.ListenHost))
	set(10, bts(p.GSOEnabled))
	set(11, sanitize(p.DNSTTPublicKey))
	set(12, sanitize(p.SOCKSUser))
	set(13, sanitize(p.SOCKSPass))
	set(14, bts(p.UsesSSH()))
	set(15, sanitize(p.SSHUser))
	set(16, sanitize(p.SSHPass))
	set(17, strconv.Itoa(p.SSHPort))
	set(19, "0")
	set(19, sanitize(p.SSHHost))
	set(20, "0")
	set(21, sanitize(p.DoHURL))
	set(22, p.DNSTransport)
	set(23, p.SSHAuthType)
	set(24, b64(p.SSHPrivateKey))
	set(25, b64(p.SSHKeyPass))
	set(26, b64(p.TorBridges))
	set(27, bts(p.DNSTTAuthoritative))
	set(28, strconv.Itoa(p.NaivePort))
	set(29, sanitize(p.NaiveUser))
	set(30, b64(p.NaivePass))
	set(31, bts(p.IsLocked))
	set(32, sanitize(p.LockPasswordHash))
	set(33, strconv.FormatInt(p.ExpirationDate, 10))
	set(34, bts(p.AllowSharing))
	set(35, sanitize(p.BoundDeviceID))
	set(36, "0")
	set(37, hidden)
	set(38, bts(p.NoizStealth))
	set(39, strconv.Itoa(p.DNSPayloadSize))
	set(40, strconv.Itoa(p.SOCKSServerPort))
	set(41, bts(p.VayCompat))
	set(42, sanitize(p.VayRecordType))
	set(43, strconv.Itoa(p.VayMaxQnameLen))
	set(44, strconv.FormatFloat(p.VayRPS, 'g', -1, 64))
	set(45, strconv.Itoa(p.VayIdleTimeout))
	set(46, strconv.Itoa(p.VayKeepalive))
	set(47, strconv.Itoa(p.VayUdpTimeout))
	set(48, strconv.Itoa(p.VayMaxNumLabels))
	set(49, strconv.Itoa(p.VayClientIDSize))
	set(50, bts(p.SSHTlsEnabled))
	set(51, sanitize(p.SSHTlsSni))
	set(52, sanitize(p.SSHHttpHost))
	set(53, strconv.Itoa(p.SSHHttpPort))
	set(54, sanitize(p.SSHHttpCustomHost))
	set(55, bts(p.SSHWsEnabled))
	set(56, sanitize(p.SSHWsPath))
	set(57, bts(p.SSHWsUseTls))
	set(58, sanitize(p.SSHWsCustomHost))
	set(59, b64(p.SSHPayload))
	set(60, p.ResolverMode)
	set(61, strconv.Itoa(p.RRSpreadCount))
	set(62, sanitize(p.VlessUUID))
	set(63, sanitize(p.VlessSecurity))
	set(64, sanitize(p.VlessTransport))
	set(65, sanitize(p.VlessWsPath))
	set(66, sanitize(p.CdnIp))
	set(67, strconv.Itoa(p.CdnPort))
	set(68, bts(p.SniFragmentEnabled))
	set(69, sanitize(p.SniFragmentStrategy))
	set(70, strconv.Itoa(p.SniFragmentDelayMs))
	set(71, "") // retired in v28, kept so v27 readers stay aligned
	set(72, bts(p.ChPaddingEnabled))
	set(73, bts(p.WsHeaderObfuscation))
	set(74, bts(p.WsPaddingEnabled))
	set(75, strconv.Itoa(p.SniSpoofTtl))
	set(76, sanitize(p.FakeDecoyHost))
	set(77, strconv.Itoa(p.TcpMaxSeg))
	set(78, sanitize(p.VlessSni))
	set(79, bts(p.SoarDiscovery))
	set(80, sanitize(p.SoarCountry))
	set(81, sanitize(p.SoarTcpMode))
	set(82, sanitize(p.SoarDiscoveryList))
	set(83, sanitize(p.SoarDiscoveryCustom))

	joined := strings.Join(f, fieldDelim)
	return schemeSlipNet + base64.StdEncoding.EncodeToString([]byte(joined))
}

// ParseURI reads a slipnet:// (or vless://) config. Unknown tunnel types are
// kept verbatim so an imported profile survives a re-export.
func ParseURI(uri string) (*Profile, error) {
	uri = strings.TrimSpace(strings.Join(strings.Fields(uri), ""))
	lower := strings.ToLower(uri)

	if strings.HasPrefix(lower, schemeVLESS) {
		return parseVLESSURI(uri)
	}
	var body string
	switch {
	case strings.HasPrefix(lower, schemeEnc):
		return nil, ErrEncrypted
	case strings.HasPrefix(lower, schemeSlipNet):
		body = uri[len(schemeSlipNet):]
	case strings.HasPrefix(lower, "slipnet:"):
		return nil, fmt.Errorf("expected a slipnet:// config, got %q", first(uri, 40))
	default:
		body = uri // tolerate a bare base64 payload
	}

	raw, err := base64.StdEncoding.DecodeString(body)
	if err != nil {
		padded := body
		for len(padded)%4 != 0 {
			padded += "="
		}
		raw, err = base64.StdEncoding.DecodeString(padded)
		if err != nil {
			return nil, fmt.Errorf("base64 decode failed: %w", err)
		}
	}
	fields := strings.Split(string(raw), fieldDelim)
	if len(fields) < 12 {
		return nil, fmt.Errorf("config too short: %d fields, need at least 12", len(fields))
	}

	get := func(i int) string {
		if i < len(fields) {
			return fields[i]
		}
		return ""
	}
	unb64 := func(s string) string {
		if s == "" {
			return ""
		}
		if b, err := base64.StdEncoding.DecodeString(s); err == nil {
			return string(b)
		}
		return s
	}

	p := NewProfile(get(1))
	p.Version = get(0)
	p.Name = get(2)
	p.Domain = get(3)
	p.Resolvers = ParseResolvers(get(4))
	p.AuthoritativeMode = atob(get(5))
	p.KeepAliveInterval = atoi(get(6), 5000)
	if v := get(7); v != "" {
		p.CongestionControl = v
	}
	if v := atoi(get(8), 0); v > 0 {
		p.ListenPort = v
	}
	if v := get(9); v != "" {
		p.ListenHost = v
	}
	p.GSOEnabled = atob(get(10))
	p.DNSTTPublicKey = get(11)
	p.SOCKSUser = get(12)
	p.SOCKSPass = get(13)

	p.SSHEnabled = atob(get(14))
	p.SSHUser = get(15)
	p.SSHPass = get(16)
	if v := atoi(get(17), 0); v > 0 {
		p.SSHPort = v
	}
	if v := get(19); v != "" {
		p.SSHHost = v
	}
	p.DoHURL = get(21)
	if v := get(22); v != "" {
		p.DNSTransport = v
	}
	if v := get(23); v != "" {
		p.SSHAuthType = v
	}
	p.SSHPrivateKey = unb64(get(24))
	p.SSHKeyPass = unb64(get(25))
	p.TorBridges = unb64(get(26))
	p.DNSTTAuthoritative = atob(get(27))
	if v := atoi(get(28), 0); v > 0 {
		p.NaivePort = v
	}
	p.NaiveUser = get(29)
	p.NaivePass = unb64(get(30))
	p.IsLocked = atob(get(31))
	p.LockPasswordHash = get(32)
	p.ExpirationDate = int64(atoi(get(33), 0))
	p.AllowSharing = atob(get(34))
	p.BoundDeviceID = get(35)

	p.ResolversHidden = atob(get(36))
	if alt := ParseResolvers(get(37)); len(alt) > 0 && len(p.Resolvers) == 0 {
		p.Resolvers = alt
		p.ResolversHidden = true
	}
	if alt := ParseResolvers(get(37)); len(alt) > 0 {
		p.DefaultResolvers = alt
	}
	p.NoizStealth = atob(get(38))
	p.DNSPayloadSize = atoi(get(39), 0)
	if v := atoi(get(40), 0); v > 0 {
		p.SOCKSServerPort = v
	}

	p.VayCompat = atob(get(41))
	if v := get(42); v != "" {
		p.VayRecordType = v
	}
	if v := atoi(get(43), 0); v > 0 {
		p.VayMaxQnameLen = v
	}
	p.VayRPS = atof(get(44), 0)
	p.VayIdleTimeout = atoi(get(45), 0)
	p.VayKeepalive = atoi(get(46), 0)
	p.VayUdpTimeout = atoi(get(47), 0)
	p.VayMaxNumLabels = atoi(get(48), 0)
	p.VayClientIDSize = atoi(get(49), 0)

	p.SSHTlsEnabled = atob(get(50))
	p.SSHTlsSni = get(51)
	p.SSHHttpHost = get(52)
	if v := atoi(get(53), 0); v > 0 {
		p.SSHHttpPort = v
	}
	p.SSHHttpCustomHost = get(54)
	p.SSHWsEnabled = atob(get(55))
	if v := get(56); v != "" {
		p.SSHWsPath = v
	}
	p.SSHWsUseTls = atob(get(57))
	p.SSHWsCustomHost = get(58)
	p.SSHPayload = unb64(get(59))
	if v := get(60); v != "" {
		p.ResolverMode = v
	}
	if v := atoi(get(61), 0); v > 0 {
		p.RRSpreadCount = v
	}

	p.VlessUUID = get(62)
	if v := get(63); v != "" {
		p.VlessSecurity = v
	}
	if v := get(64); v != "" {
		p.VlessTransport = v
	}
	if v := get(65); v != "" {
		p.VlessWsPath = v
	}
	p.CdnIp = get(66)
	if v := atoi(get(67), 0); v > 0 {
		p.CdnPort = v
	}
	p.SniFragmentEnabled = atob(get(68))
	if v := get(69); v != "" {
		p.SniFragmentStrategy = v
	}
	if v := atoi(get(70), 0); v > 0 {
		p.SniFragmentDelayMs = v
	}
	p.ChPaddingEnabled = atob(get(72))
	p.WsHeaderObfuscation = atob(get(73))
	p.WsPaddingEnabled = atob(get(74))
	if v := atoi(get(75), 0); v > 0 {
		p.SniSpoofTtl = v
	}
	p.FakeDecoyHost = get(76)
	p.TcpMaxSeg = atoi(get(77), 0)
	p.VlessSni = get(78)
	p.SoarDiscovery = atob(get(79))
	p.SoarCountry = get(80)
	if v := get(81); v != "" {
		p.SoarTcpMode = v
	}
	if v := get(82); v != "" {
		p.SoarDiscoveryList = v
	}
	p.SoarDiscoveryCustom = get(83)

	if p.Name == "" {
		p.Name = p.Domain
	}
	if p.Name == "" {
		p.Name = "Imported profile"
	}
	if _, ok := TunnelByID(p.Tunnel); !ok {
		p.Tunnel = TunnelDNSTT
	}
	p.SourceURI = URI(p)
	return p, nil
}

// parseVLESSURI understands the standard vless:// link format:
//
//	vless://<uuid>@<server>:<port>?encryption=none&security=tls&type=ws&path=/x&host=h&sni=s#name
func parseVLESSURI(uri string) (*Profile, error) {
	body := uri[len(schemeVLESS):]
	frag := ""
	if i := strings.IndexByte(body, '#'); i >= 0 {
		frag = body[i+1:]
		body = body[:i]
	}
	rest := body
	query := ""
	if i := strings.IndexByte(rest, '?'); i >= 0 {
		rest, query = rest[:i], rest[i+1:]
	}
	at := strings.LastIndex(rest, "@")
	if at < 0 {
		return nil, errors.New("vless URI missing server address")
	}
	uuid, hostport := rest[:at], rest[at+1:]
	host := hostport
	port := 443
	if i := strings.LastIndex(hostport, ":"); i > 0 {
		host = hostport[:i]
		if v, err := strconv.Atoi(hostport[i+1:]); err == nil {
			port = v
		}
	}
	q, err := urlQuery(query)
	if err != nil {
		return nil, fmt.Errorf("vless parameters: %w", err)
	}

	p := NewProfile(TunnelVLESS)
	p.Name = firstNonEmpty(frag, host)
	p.Domain = firstNonEmpty(q.Get("host"), host)
	p.VlessUUID = uuid
	p.CdnIp = host
	p.CdnPort = port
	p.VlessSecurity = firstNonEmpty(q.Get("security"), "tls")
	p.VlessTransport = firstNonEmpty(q.Get("type"), "ws")
	p.VlessWsPath = firstNonEmpty(q.Get("path"), "/")
	p.VlessSni = firstNonEmpty(q.Get("sni"), p.Domain)
	p.SSHHost = "127.0.0.1"
	if enc := q.Get("encryption"); enc != "" && enc != "none" {
		return nil, fmt.Errorf("vless encryption=%q is not supported", enc)
	}
	return p, nil
}

// urlValues is a decoded query string. Keys are percent-decoded and lookups are
// exact, mirroring net/url.Values.Get for the single-valued case.
type urlValues map[string]string

func (v urlValues) Get(name string) string { return v[name] }

func urlQuery(raw string) (urlValues, error) {
	out := urlValues{}
	for raw != "" {
		var kv string
		if i := strings.IndexByte(raw, '&'); i >= 0 {
			kv, raw = raw[:i], raw[i+1:]
		} else {
			kv, raw = raw, ""
		}
		if kv == "" {
			continue
		}
		k, v := kv, ""
		if i := strings.IndexByte(kv, '='); i >= 0 {
			k, v = kv[:i], kv[i+1:]
		}
		out[unpercent(k)] = unpercent(v)
	}
	if len(out) == 0 {
		return out, nil
	}
	return out, nil
}

func unpercent(s string) string {
	if !strings.Contains(s, "%") {
		return strings.ReplaceAll(s, "+", " ")
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		switch {
		case s[i] == '%' && i+2 < len(s):
			if v, err := strconv.ParseUint(s[i+1:i+3], 16, 8); err == nil {
				b.WriteByte(byte(v))
				i += 2
				continue
			}
			fallthrough
		case s[i] == '+':
			b.WriteByte(' ')
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

// sanitize removes the field delimiter, exactly like ConfigExporter.sanitize.
func sanitize(v string) string { return strings.ReplaceAll(v, fieldDelim, "") }

func first(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

var idEncoding = base32.StdEncoding.WithPadding(base32.NoPadding)

// newID is a short, sortable, collision-resistant identifier. It is generated
// from the clock plus randomness because profile IDs never leave the machine.
func newID() string {
	var b [10]byte
	nano := time.Now().UnixNano()
	for i := 0; i < 8; i++ {
		b[i] = byte(nano >> (8 * (7 - i)))
	}
	r := rand.Int31()
	b[8] = byte(r >> 8)
	b[9] = byte(r)
	return strings.ToLower(strings.TrimRight(idEncoding.EncodeToString(b[:]), "="))
}

func nowMillis() int64 { return time.Now().UnixMilli() }
