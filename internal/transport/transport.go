// Package transport builds the byte stream an SSH (or plain) profile rides on:
// TCP, optionally through an HTTP CONNECT proxy, optionally wrapped in TLS with
// a custom SNI, optionally inside a WebSocket, and optionally prefixed with raw
// payload bytes used to disguise the handshake from DPI.
package transport

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"
)

// Options mirrors the SSH transport fields of a SlipNet profile.
type Options struct {
	// TLS wrapping (stunnel-style) with an explicit SNI.
	TLS             bool
	ServerName      string
	InsecureSkipVer bool
	ALPN            []string

	// HTTP CONNECT proxy in front of everything.
	ProxyHost string
	ProxyPort int
	// ProxyHostHeader overrides the Host header of the CONNECT request, which
	// is how CDN facades are addressed.
	ProxyHostHeader string

	// WebSocket framing on top of the (optionally TLS) stream.
	WS         bool
	WSPath     string
	WSUseTLS   bool
	WSCustomHost string
	WSHeaders  map[string]string

	// Payload is sent verbatim before the protocol handshake. It supports the
	// [host], [port], [crlf], [cr] and [lf] placeholders.
	Payload string

	// Timeout bounds the whole dial, not just the TCP connect.
	Timeout time.Duration

	// Logf receives progress lines; may be nil.
	Logf func(format string, args ...any)
}

// ErrNoAddress is returned when nothing was given to dial.
var ErrNoAddress = errors.New("transport: no address")

// Dial opens the stream described by o to addr (host:port).
func Dial(ctx context.Context, addr string, o Options) (net.Conn, error) {
	if addr == "" {
		return nil, ErrNoAddress
	}
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		host, portStr = addr, "22"
	}
	port, _ := strconv.Atoi(portStr)
	if o.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, o.Timeout)
		defer cancel()
	}
	logf := o.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}

	// 1. Reach the peer: either directly or through an HTTP CONNECT proxy.
	var conn net.Conn
	tcpHost, tcpPort := host, portStr
	viaProxy := o.ProxyHost != "" && o.ProxyPort > 0
	if viaProxy {
		tcpHost, tcpPort = o.ProxyHost, strconv.Itoa(o.ProxyPort)
	}
	d := net.Dialer{Timeout: 15 * time.Second}
	conn, err = d.DialContext(ctx, "tcp", net.JoinHostPort(tcpHost, tcpPort))
	if err != nil {
		return nil, fmt.Errorf("dial %s: %w", net.JoinHostPort(tcpHost, tcpPort), err)
	}
	if viaProxy {
		logf("HTTP CONNECT via %s", net.JoinHostPort(tcpHost, tcpPort))
		wrapped, err := httpConnect(ctx, conn, host, port, o.ProxyHostHeader)
		if err != nil {
			_ = conn.Close()
			return nil, err
		}
		conn = wrapped
	}

	// 2. Raw prefix bytes, sent before any handshake so DPI sees something
	//    innocuous first. Placeholders are resolved against the real target.
	if o.Payload != "" {
		pre := ExpandPayload(o.Payload, host, port)
		if _, err := conn.Write(pre); err != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("payload prefix: %w", err)
		}
		logf("sent %d payload prefix bytes", len(pre))
	}

	// 3. TLS, either from the profile's sshTlsEnabled or because wss:// was asked for.
	needTLS := o.TLS || (o.WS && o.WSUseTLS)
	if needTLS {
		sn := o.ServerName
		if sn == "" {
			sn = host
		}
		if o.WSCustomHost != "" && sn == host {
			sn = stripPort(o.WSCustomHost)
		}
		conf := &tls.Config{
			ServerName:         sn,
			InsecureSkipVerify: o.InsecureSkipVer, // #nosec G402 -- decoy SNI is the point
			MinVersion:         tls.VersionTLS12,
		}
		if len(o.ALPN) > 0 {
			conf.NextProtos = o.ALPN
		}
		if conf.ServerName == "" {
			conf.ServerName = "example.com"
		}
		tconn := tls.Client(conn, conf)
		if err := tconn.HandshakeContext(ctx); err != nil {
			_ = tconn.Close()
			return nil, fmt.Errorf("TLS handshake (SNI %s): %w", conf.ServerName, err)
		}
		logf("TLS established, SNI=%s", conf.ServerName)
		conn = tconn
	}

	// 4. WebSocket framing.
	if o.WS {
		wsHost := o.WSCustomHost
		if wsHost == "" {
			wsHost = net.JoinHostPort(host, portStr)
		}
		logf("WebSocket upgrade on %s%s", wsHost, o.WSPath)
		wsc, err := DialWebSocket(ctx, conn, wsHost, o.WSPath, o.WSHeaders)
		if err != nil {
			_ = conn.Close()
			return nil, err
		}
		conn = wsc
	}
	return conn, nil
}

// httpConnect issues CONNECT host:port and waits for a 200.
func httpConnect(ctx context.Context, conn net.Conn, host string, port int, hostHeader string) (net.Conn, error) {
	target := net.JoinHostPort(host, strconv.Itoa(port))
	if hostHeader == "" {
		hostHeader = target
	}
	req := "CONNECT " + target + " HTTP/1.1\r\n" +
		"Host: " + hostHeader + "\r\n" +
		"User-Agent: Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0 Safari/537.36\r\n" +
		"Proxy-Connection: keep-alive\r\n\r\n"

	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	} else {
		_ = conn.SetDeadline(time.Now().Add(20 * time.Second))
	}
	if _, err := conn.Write([]byte(req)); err != nil {
		return nil, fmt.Errorf("CONNECT request: %w", err)
	}

	buf := make([]byte, 0, 1024)
	var tmp [512]byte
	for {
		n, rerr := conn.Read(tmp[:])
		if n > 0 {
			buf = append(buf, tmp[:n]...)
			i := bytes.Index(buf, []byte("\r\n\r\n"))
			if i < 0 {
				if len(buf) > 8192 {
					return nil, errors.New("CONNECT response headers too large")
				}
				continue
			}
			head := string(buf[:i+4])
			if !strings.Contains(head, " 200") {
				return nil, fmt.Errorf("CONNECT rejected: %s", firstLine(head))
			}
			_ = conn.SetDeadline(time.Time{})
			// A proxy may already have returned tunnel bytes with its response.
			if rest := buf[i+4:]; len(rest) > 0 {
				return &prefixedConn{Conn: conn, prefix: rest}, nil
			}
			return conn, nil
		}
		if rerr != nil {
			return nil, fmt.Errorf("CONNECT response: %w", rerr)
		}
	}
}

// prefixedConn replays bytes that were read ahead of the stream.
type prefixedConn struct {
	net.Conn
	prefix []byte
}

func (p *prefixedConn) Read(b []byte) (int, error) {
	if len(p.prefix) > 0 {
		n := copy(b, p.prefix)
		p.prefix = p.prefix[n:]
		return n, nil
	}
	return p.Conn.Read(b)
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\r'); i > 0 {
		return s[:i]
	}
	return strings.TrimSpace(s)
}

func stripPort(host string) string {
	if h, _, err := net.SplitHostPort(host); err == nil {
		return h
	}
	return strings.TrimPrefix(strings.TrimPrefix(host, "https://"), "http://")
}

// ExpandPayload resolves the documented placeholders and escape sequences.
func ExpandPayload(tmpl string, host string, port int) []byte {
	r := strings.NewReplacer(
		"[host]", host,
		"[port]", strconv.Itoa(port),
		"[crlf]", "\r\n",
		"[cr]", "\r",
		"[lf]", "\n",
		`\r\n`, "\r\n",
		`\n`, "\n",
		`\r`, "\r",
		`\t`, "\t",
	)
	return []byte(r.Replace(tmpl))
}
