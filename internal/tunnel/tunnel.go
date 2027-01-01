// Package tunnel turns a SlipNet profile into an address-aware outbound dialer
// ("exit"). Every tunnel family gets its own builder; the rest of the engine
// only ever sees the Exit interface, which keeps the GUI independent of
// protocol details.
package tunnel

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/zodiacse7en/slipnet-desktop/internal/dnsx"
	"github.com/zodiacse7en/slipnet-desktop/internal/logx"
	"github.com/zodiacse7en/slipnet-desktop/internal/model"
	"github.com/zodiacse7en/slipnet-desktop/internal/proxy"
	"github.com/zodiacse7en/slipnet-desktop/internal/sshx"
	"github.com/zodiacse7en/slipnet-desktop/internal/statconn"
	"github.com/zodiacse7en/slipnet-desktop/internal/transport"

	"noizdns/mobile"
	"vaydns-mobile/vaydns"
)

// Exit dials targets through the tunnel and owns whatever it started.
type Exit interface {
	DialContext(ctx context.Context, network, addr string) (net.Conn, error)
	Description() string
	Close() error
}

// CarriesTCP reports whether an exit can carry a TCP connection.
//
// A profile that only encrypts DNS has no TCP path, so the engine cannot ask
// it to reach anything and must not pretend the check failed.
func CarriesTCP(e Exit) bool {
	if c, ok := e.(interface{ CarriesTCP() bool }); ok {
		return c.CarriesTCP()
	}
	return true
}

// Config carries the runtime knobs the engine passes down.
type Config struct {
	Log      *logx.Logger
	Up       *atomic.Int64
	Down     *atomic.Int64
	Resolver string // overrides the profile resolvers when non-empty
	UTLS     string // uTLS fingerprint, "" = library default
	Direct   bool   // force a direct connection to the authoritative server
}

func (c Config) logger() *logx.Logger {
	if c.Log == nil {
		return logx.NewBus(1).Logger("tunnel")
	}
	return c.Log
}

// ErrUnsupported marks tunnel types whose core is not available on desktop.
type ErrUnsupported struct{ Tunnel string }

func (e ErrUnsupported) Error() string {
	meta, ok := model.TunnelByID(e.Tunnel)
	if ok && meta.Blurb != "" {
		return meta.Blurb
	}
	return fmt.Sprintf("tunnel type %q is not supported by the desktop engine", e.Tunnel)
}

// Build creates the exit for a profile. It blocks until the tunnel is usable,
// so the caller can report a failure as a connect error.
func Build(p *model.Profile, cfg Config) (Exit, error) {
	if msg := p.Validate(); msg != "" {
		if !p.Meta().Supports {
			return nil, ErrUnsupported{Tunnel: p.Tunnel}
		}
		return nil, errors.New(msg)
	}
	switch p.Meta().Kind {
	case model.KindDNSTunnel:
		return buildDNSTunnel(p, cfg)
	case model.KindSSH:
		return buildSSH(p, cfg)
	case model.KindSOCKS:
		return buildSOCKS(p, cfg)
	case model.KindDoH:
		return buildDoH(p, cfg)
	default:
		return nil, ErrUnsupported{Tunnel: p.Tunnel}
	}
}

// DNSAddr renders the resolver list the way the tunnel libraries expect it.
// Mirrors cli.formatDNSAddr so behaviour stays identical between clients.
func DNSAddr(p *model.Profile, override string) string {
	resolvers := p.Resolvers
	if override != "" {
		resolvers = []model.Resolver{{Host: override, Port: 53}}
	}
	if len(resolvers) == 0 && p.DNSTransport == "doh" && p.DoHURL != "" {
		return p.DoHURL
	}
	var addrs []string
	for _, r := range resolvers {
		host := r.Host
		if host == "" {
			continue
		}
		port := r.Port
		if port == 0 {
			port = 53
		}
		switch strings.ToLower(p.DNSTransport) {
		case "https", "doh":
			if p.DoHURL != "" {
				return p.DoHURL
			}
			return fmt.Sprintf("https://%s/dns-query", host)
		case "tls", "dot":
			if port == 53 {
				port = 853
			}
			addrs = append(addrs, fmt.Sprintf("tls://%s:%d", host, port))
		case "tcp":
			addrs = append(addrs, fmt.Sprintf("tcp://%s:%d", host, port))
		default:
			addrs = append(addrs, fmt.Sprintf("%s:%d", host, port))
		}
	}
	if len(addrs) == 0 {
		return "8.8.8.8:53"
	}
	return strings.Join(addrs, ",")
}

// AuthoritativeAddr finds the IP that actually serves the tunnel domain. It is
// the fallback for configs whose DNS delegation is not live yet.
func AuthoritativeAddr(domain string) string {
	if domain == "" {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	nss, err := net.DefaultResolver.LookupNS(ctx, domain)
	if err == nil && len(nss) > 0 {
		for _, ns := range nss {
			if ip := firstIP(ctx, ns.Host); ip != "" {
				return ip
			}
		}
	}
	// Convention used by SlipGate: ns.<parent> points at the tunnel server.
	parent := domain
	if i := strings.IndexByte(domain, '.'); i > 0 {
		parent = domain[i+1:]
	}
	if ip := firstIP(ctx, "ns."+parent); ip != "" {
		return ip
	}
	return firstIP(ctx, "ns."+domain)
}

func firstIP(ctx context.Context, host string) string {
	if host == "" {
		return ""
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.String()
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil || len(ips) == 0 {
		return ""
	}
	for _, ip := range ips {
		if v4 := ip.IP.To4(); v4 != nil {
			return v4.String()
		}
	}
	return ips[0].IP.String()
}

// dnsTunnel is the shared shape of the dnstt/noizdns and vaydns clients.
type dnsTunnel interface {
	Start() error
	Stop()
	IsRunning() bool
}

type dnsExit struct {
	tunnel   dnsTunnel
	inner    Exit
	kind     string
	endpoint string
	log      *logx.Logger
}

func (e *dnsExit) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	return e.inner.DialContext(ctx, network, addr)
}

// CarriesTCP reports whether this exit can carry a TCP connection.
func (e *dnsExit) CarriesTCP() bool { return CarriesTCP(e.inner) }

func (e *dnsExit) Description() string { return e.kind + " → " + e.endpoint }

// Err reports a background failure of the wrapped layer so the engine can
// rebuild the whole stack instead of waiting for a client-visible error.
func (e *dnsExit) Err() error {
	if hc, ok := e.inner.(interface{ Err() error }); ok {
		return hc.Err()
	}
	return nil
}

func (e *dnsExit) DNSAddress() string { return "" }

func (e *dnsExit) Close() error {
	if e.inner != nil {
		_ = e.inner.Close()
	}
	if e.tunnel != nil {
		e.tunnel.Stop()
	}
	return nil
}

func buildDNSTunnel(p *model.Profile, cfg Config) (Exit, error) {
	log := cfg.logger()
	dnsAddr := DNSAddr(p, cfg.Resolver)
	if cfg.Direct {
		if ip := AuthoritativeAddr(p.Domain); ip != "" {
			log.Infof("direct mode: connecting to the authoritative server %s", ip)
			dnsAddr = net.JoinHostPort(ip, "53")
		} else {
			log.Warnf("direct mode requested but no authoritative server was found for %s", p.Domain)
		}
	}

	internal, err := loopbackAddr()
	if err != nil {
		return nil, err
	}

	t, err := startTunnel(p, cfg, dnsAddr, internal, func(addr string) (dnsTunnel, error) {
		return startDNSTunnel(p, cfg, addr, internal)
	})
	if err != nil {
		return nil, err
	}

	inner, err := wrapDNSTunnel(p, internal, cfg)
	if err != nil {
		t.Stop()
		return nil, err
	}
	kind := "dnstt"
	switch p.Tunnel {
	case model.TunnelNoizDNS, model.TunnelNoizDNSSSH:
		kind = "noizdns"
	case model.TunnelVayDNS, model.TunnelVayDNSSSH:
		kind = "vaydns"
	}
	if p.UsesSSH() {
		kind += "+ssh"
	}
	return &dnsExit{tunnel: t, inner: inner, kind: kind, endpoint: p.Domain, log: log}, nil
}

// startTunnel starts the tunnel and falls back to plain DNS when the
// transport the profile asked for is refused.
//
// A resolver that refuses the transport - a firewall that blocks DNS over
// TCP, which is what "access denied" means on Windows - would otherwise
// leave the profile with no tunnel at all. Plain DNS over UDP is what a DNS
// tunnel normally uses, so the tunnel is tried again over UDP before the
// attempt is given up.
func startTunnel(p *model.Profile, cfg Config, dnsAddr, internal string,
	start func(addr string) (dnsTunnel, error)) (dnsTunnel, error) {
	log := cfg.logger()
	t, err := start(dnsAddr)
	if err == nil {
		return t, nil
	}
	fallback, ok := udpFallback(dnsAddr)
	if !ok {
		return nil, err
	}
	log.Warnf("the %s transport was refused (%v); trying UDP instead", transportName(p), err)
	t2, err2 := start(fallback)
	if err2 != nil {
		// The fallback failed too. The original error is the one that
		// describes the transport the profile actually asked for, so it is
		// the one worth reporting.
		log.Warnf("the UDP fallback failed as well: %v", err2)
		return nil, err
	}
	log.Warnf("the tunnel is running over UDP; the %s transport is not available on this network",
		transportName(p))
	return t2, nil
}

// startDNSTunnel builds the tunnel client and starts it.
func startDNSTunnel(p *model.Profile, cfg Config, dnsAddr, internal string) (dnsTunnel, error) {
	log := cfg.logger()
	var t dnsTunnel
	switch p.Tunnel {
	case model.TunnelVayDNS, model.TunnelVayDNSSSH:
		c, cerr := vaydns.NewClient(dnsAddr, p.Domain, p.DNSTTPublicKey, internal)
		if cerr != nil {
			return nil, fmt.Errorf("vaydns: %w", cerr)
		}
		applyVaydns(c, p, cfg)
		t = c
	default:
		c, cerr := mobile.NewClient(dnsAddr, p.Domain, p.DNSTTPublicKey, internal)
		if cerr != nil {
			return nil, fmt.Errorf("dnstt: %w", cerr)
		}
		applyDnstt(c, p, cfg)
		t = c
	}

	log.Infof("starting tunnel: domain=%s resolvers=%s", p.Domain, dnsAddr)
	start := time.Now()
	if err := t.Start(); err != nil {
		t.Stop()
		return nil, fmt.Errorf("tunnel start: %w", err)
	}
	log.Infof("tunnel up in %s (internal endpoint %s)", time.Since(start).Round(time.Millisecond), internal)
	return t, nil
}

// transportName names the DNS transport of a profile, for the messages.
func transportName(p *model.Profile) string {
	switch strings.ToLower(strings.TrimSpace(p.DNSTransport)) {
	case "tcp":
		return "TCP"
	case "dot", "tls":
		return "DoT"
	case "doh", "https":
		return "DoH"
	default:
		return "UDP"
	}
}

// udpFallback turns a resolver list that asks for TCP or DoT into the same
// list over plain DNS.
//
// The second result is false when there is nothing to fall back to: a list
// that is already UDP, or a DoH profile, which has no resolvers at all.
func udpFallback(dnsAddr string) (string, bool) {
	if dnsAddr == "" {
		return "", false
	}
	parts := strings.Split(dnsAddr, ",")
	out := make([]string, 0, len(parts))
	changed := false
	for _, part := range parts {
		part = strings.TrimSpace(part)
		switch {
		case strings.HasPrefix(part, "tcp://"):
			part = strings.TrimPrefix(part, "tcp://")
			changed = true
		case strings.HasPrefix(part, "tls://"):
			part = strings.TrimPrefix(part, "tls://")
			if strings.HasSuffix(part, ":853") {
				part = strings.TrimSuffix(part, ":853") + ":53"
			}
			changed = true
		case strings.Contains(part, "://"):
			// A DoH URL: there is no UDP behind it.
			return "", false
		}
		out = append(out, part)
	}
	if !changed {
		return "", false
	}
	return strings.Join(out, ","), true
}

// wrapDNSTunnel chains SSH when the profile asks for it, otherwise it speaks
// SOCKS5 to the tunnel's own listener.
func wrapDNSTunnel(p *model.Profile, internal string, cfg Config) (Exit, error) {
	log := cfg.logger()
	if !p.UsesSSH() {
		// The tunnel library injects the server-side SOCKS5 credentials itself,
		// so the hop to its loopback listener stays unauthenticated.
		return &proxyExit{addr: internal, label: "dns-tunnel socks5"}, nil
	}

	conn, err := net.DialTimeout("tcp", internal, 10*time.Second)
	if err != nil {
		return nil, fmt.Errorf("dial tunnel endpoint: %w", err)
	}
	host := p.SSHHost
	if host == "" {
		host = "127.0.0.1"
	}
	log.Infof("SSH handshake through the DNS tunnel (user=%s host=%s)", p.SSHUser, host)
	cl, err := sshx.Dial(context.Background(), statconn.Wrap(conn, cfg.Up, cfg.Down), sshx.Options{
		User:       p.SSHUser,
		Password:   sshPassword(p),
		PrivateKey: p.SSHPrivateKey,
		Passphrase: p.SSHKeyPass,
		Host:       host,
		Port:       p.SSHPort,
		Timeout:    20 * time.Second,
		KeepAlive:  time.Duration(p.KeepAliveInterval) * time.Millisecond,
		Logf:       log.Infof,
	})
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	log.Infof("SSH session established over the DNS tunnel")
	return &sshExit{client: cl, closers: []io.Closer{conn}, label: "dns+ssh"}, nil
}

func sshPassword(p *model.Profile) string {
	if p.SSHAuthType == "key" {
		return ""
	}
	return p.SSHPass
}

func applyDnstt(c *mobile.DnsttClient, p *model.Profile, cfg Config) {
	c.SetAuthoritativeMode(p.AuthoritativeMode || p.DNSTTAuthoritative)
	switch p.Tunnel {
	case model.TunnelNoizDNS, model.TunnelNoizDNSSSH:
		c.SetNoizMode(true)
		if p.NoizStealth {
			c.SetStealthMode(true)
		}
	default:
		c.SetNoizMode(false)
	}
	if p.DNSPayloadSize > 0 {
		c.SetMaxPayload(p.DNSPayloadSize)
	}
	if cfg.UTLS != "" {
		c.SetUTLSFingerprint(cfg.UTLS)
	}
	// Credentials are injected toward the server only when the tunnel carries
	// SOCKS5 itself; the +SSH variants carry raw SSH instead.
	if !p.UsesSSH() && p.SOCKSUser != "" {
		c.SetSocksCredentials(p.SOCKSUser, p.SOCKSPass)
	}
	if mode := p.ResolverMode; mode != "" {
		c.SetResolverMode(mode)
	}
	if p.RRSpreadCount > 0 {
		c.SetRRSpreadCount(int64(p.RRSpreadCount))
	}
}

func applyVaydns(c *vaydns.VaydnsClient, p *model.Profile, cfg Config) {
	c.SetDnsttCompat(p.VayCompat)
	if p.VayRecordType != "" {
		c.SetRecordType(p.VayRecordType)
	}
	if p.VayMaxQnameLen > 0 {
		c.SetMaxQnameLen(p.VayMaxQnameLen)
	}
	if p.VayRPS > 0 {
		c.SetRPS(p.VayRPS)
	}
	if p.VayIdleTimeout > 0 {
		c.SetIdleTimeout(p.VayIdleTimeout)
	}
	if p.VayKeepalive > 0 {
		c.SetKeepAlive(p.VayKeepalive)
	}
	if p.VayUdpTimeout > 0 {
		c.SetUDPTimeout(p.VayUdpTimeout)
	}
	if p.VayMaxNumLabels > 0 {
		c.SetMaxNumLabels(p.VayMaxNumLabels)
	}
	if p.VayClientIDSize > 0 {
		c.SetClientIDSize(p.VayClientIDSize)
	}
	if p.DNSPayloadSize > 0 {
		c.SetMaxPayload(p.DNSPayloadSize)
	}
	if cfg.UTLS != "" {
		c.SetUTLSFingerprint(cfg.UTLS)
	}
	if p.SOCKSUser != "" {
		c.SetSocksCredentials(p.SOCKSUser, p.SOCKSPass)
	}
	if p.ResolverMode != "" {
		c.SetResolverMode(p.ResolverMode)
	}
	if p.RRSpreadCount > 0 {
		c.SetRRSpreadCount(int64(p.RRSpreadCount))
	}
}

// proxyExit reaches the network through an existing SOCKS5 endpoint.
type proxyExit struct {
	addr       string
	user, pass string
	label      string
	closers    []io.Closer
}

func (e *proxyExit) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	return proxy.SocksDial(ctx, e.addr, e.user, e.pass, addr)
}
func (e *proxyExit) Description() string { return e.label + " " + e.addr }

// CarriesTCP reports whether this exit can carry a TCP connection.
func (e *proxyExit) CarriesTCP() bool { return true }
// Err always returns nil: an upstream SOCKS5 proxy has no background signal.
func (e *proxyExit) Err() error { return nil }

func (e *proxyExit) Close() error {
	for _, c := range e.closers {
		_ = c.Close()
	}
	return nil
}

// sshExit dials through an SSH session.
type sshExit struct {
	client  *sshx.Client
	closers []io.Closer
	label   string
}

func (e *sshExit) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	conn, err := e.client.DialContext(ctx, network, addr)
	if err != nil {
		return nil, err
	}
	return statconn.Wrap(conn, nil, nil), nil
}

func (e *sshExit) Description() string { return e.label }

// CarriesTCP reports whether this exit can carry a TCP connection.
func (e *sshExit) CarriesTCP() bool { return true }

// Err returns the first SSH keepalive failure, if any.
func (e *sshExit) Err() error { return e.client.Err() }

func (e *sshExit) Close() error {
	if e.client != nil {
		_ = e.client.Close()
	}
	for _, c := range e.closers {
		_ = c.Close()
	}
	return nil
}

func buildSSH(p *model.Profile, cfg Config) (Exit, error) {
	log := cfg.logger()
	host := p.SSHHost
	if host == "" || host == "127.0.0.1" {
		host = p.Domain
	}
	port := p.SSHPort
	if port == 0 {
		port = 22
	}
	addr := net.JoinHostPort(host, strconv.Itoa(port))

	o := transport.Options{
		TLS:             p.SSHTlsEnabled,
		ServerName:      p.SSHTlsSni,
		InsecureSkipVer: true,
		ProxyHost:       p.SSHHttpHost,
		ProxyPort:       p.SSHHttpPort,
		ProxyHostHeader: p.SSHHttpCustomHost,
		WS:              p.SSHWsEnabled,
		WSPath:          p.SSHWsPath,
		WSUseTLS:        p.SSHWsUseTls,
		WSCustomHost:    p.SSHWsCustomHost,
		Payload:         p.SSHPayload,
		Timeout:         25 * time.Second,
		Logf:            log.Infof,
	}
	log.Infof("dialing SSH at %s", addr)
	stream, err := transport.Dial(context.Background(), addr, o)
	if err != nil {
		return nil, err
	}
	cl, err := sshx.Dial(context.Background(), statconn.Wrap(stream, cfg.Up, cfg.Down), sshx.Options{
		User:       p.SSHUser,
		Password:   sshPassword(p),
		PrivateKey: p.SSHPrivateKey,
		Passphrase: p.SSHKeyPass,
		Host:       host,
		Port:       port,
		Timeout:    20 * time.Second,
		KeepAlive:  time.Duration(p.KeepAliveInterval) * time.Millisecond,
		Logf:       log.Infof,
	})
	if err != nil {
		_ = stream.Close()
		return nil, err
	}
	log.Infof("SSH session established with %s", host)
	return &sshExit{client: cl, closers: []io.Closer{stream}, label: "ssh " + addr}, nil
}

func buildSOCKS(p *model.Profile, cfg Config) (Exit, error) {
	log := cfg.logger()
	host := p.Domain
	port := p.SOCKSServerPort
	if port == 0 {
		port = 1080
	}
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	log.Infof("chaining to SOCKS5 upstream %s", addr)
	return &proxyExit{addr: addr, user: p.SOCKSUser, pass: p.SOCKSPass, label: "socks5"}, nil
}

// dohExit exposes DNS over HTTPS as a local stub resolver. It cannot proxy TCP,
// which the description makes obvious in the UI.
type dohExit struct {
	srv   *dnsx.LocalServer
	url   string
	up    *atomic.Int64
	down  *atomic.Int64
}

func (e *dohExit) DialContext(context.Context, string, string) (net.Conn, error) {
	return nil, errors.New("this profile encrypts DNS only; point your system DNS at the address shown in the status card")
}
func (e *dohExit) Description() string { return "doh " + e.url + " (DNS only)" }

// CarriesTCP reports whether this exit can carry a TCP connection. A profile
// that only encrypts DNS cannot, so there is nothing for the engine to test.
func (e *dohExit) CarriesTCP() bool { return false }
func (e *dohExit) DNSAddress() string  { return e.srv.Addr() }
func (e *dohExit) Close() error        { return e.srv.Close() }

func buildDoH(p *model.Profile, cfg Config) (Exit, error) {
	log := cfg.logger()
	port := p.ListenPort
	if port == 0 {
		port = 15353
	}
	up := &dnsx.Server{
		Transport:   "doh",
		DoHURL:      p.DoHURL,
		ServerName:  "",
		InsecureTLS: false,
		Timeout:     10 * time.Second,
	}
	addr := net.JoinHostPort(orDefault(p.ListenHost, "127.0.0.1"), strconv.Itoa(port))
	srv := &dnsx.LocalServer{Upstream: up}
	if err := srv.Listen(addr); err != nil {
		return nil, fmt.Errorf("local DNS stub on %s: %w", addr, err)
	}
	log.Infof("DNS-over-HTTPS stub listening on %s → %s", addr, p.DoHURL)
	return &dohExit{srv: srv, url: p.DoHURL, up: cfg.Up, down: cfg.Down}, nil
}

func orDefault(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

// loopbackAddr reserves a free 127.0.0.1 port for a tunnel's internal listener.
func loopbackAddr() (string, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", fmt.Errorf("reserve internal port: %w", err)
	}
	addr := l.Addr().String()
	_ = l.Close()
	return addr, nil
}
