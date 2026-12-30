package dnsx

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// queryTLS performs DNS-over-TCP framed over TLS (RFC 7858).
func (s *Server) queryTLS(ctx context.Context, msg []byte) ([]byte, error) {
	conf := &tls.Config{
		ServerName:         s.tlsServerName(),
		InsecureSkipVerify: s.InsecureTLS, // #nosec G402 -- opt-in per profile
		MinVersion:         tls.VersionTLS12,
	}
	d := &tls.Dialer{Config: conf, NetDialer: &net.Dialer{Timeout: s.Timeout}}
	conn, err := d.DialContext(ctx, "tcp", s.addrOr("8.8.8.8:853"))
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	var head [2]byte
	binary.BigEndian.PutUint16(head[:], uint16(len(msg)))
	if _, err := conn.Write(append(head[:], msg...)); err != nil {
		return nil, err
	}
	if _, err := io.ReadFull(conn, head[:]); err != nil {
		return nil, err
	}
	out := make([]byte, binary.BigEndian.Uint16(head[:]))
	if _, err := io.ReadFull(conn, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Server) tlsServerName() string {
	if s.ServerName != "" {
		return s.ServerName
	}
	host, _, err := net.SplitHostPort(s.Addr)
	if err != nil {
		host = s.Addr
	}
	if ip := net.ParseIP(host); ip != nil {
		// Certificates are never issued to bare IPs by public DoT providers;
		// an IP dial needs an explicit ServerName from the profile.
		return ""
	}
	return host
}

// queryDoH issues a wire-format DNS message over HTTPS (RFC 8484).
func (s *Server) queryDoH(ctx context.Context, msg []byte) ([]byte, error) {
	url := s.DoHURL
	if url == "" {
		return nil, fmt.Errorf("doh: no server URL configured")
	}
	if !strings.Contains(url, "://") {
		url = "https://" + url
	}
	if strings.HasPrefix(url, "http://") {
		url = "https://" + strings.TrimPrefix(url, "http://")
	}
	body := bytes.NewReader(msg)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/dns-message")
	req.Header.Set("Accept", "application/dns-message")
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0 Safari/537.36")

	client := s.dohttpClient()
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("doh: HTTP %d from %s", resp.StatusCode, url)
	}
	out, err := io.ReadAll(io.LimitReader(resp.Body, 65535))
	if err != nil {
		return nil, err
	}
	if ct := resp.Header.Get("Content-Type"); ct != "" && !strings.Contains(ct, "dns") && len(out) < 12 {
		return nil, fmt.Errorf("doh: unexpected response (%s, %d bytes)", ct, len(out))
	}
	return out, nil
}

func (s *Server) dohttpClient() *http.Client {
	if cached := cachedDoHClient(s); cached != nil {
		return cached
	}
	tr := &http.Transport{
		TLSClientConfig: &tls.Config{
			ServerName:         s.ServerName,
			InsecureSkipVerify: s.InsecureTLS, // #nosec G402 -- opt-in per profile
			MinVersion:         tls.VersionTLS12,
		},
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          8,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: time.Second,
		DisableKeepAlives:     false,
	}
	cl := &http.Client{Transport: tr, Timeout: 15 * time.Second}
	storeDoHClient(s, cl)
	return cl
}

// dohPools keeps one connection pool per DoH endpoint so repeated lookups
// reuse the same TLS session instead of re-handshaking for every query.
var dohPools = struct {
	mu sync.RWMutex
	m  map[string]*http.Client
}{m: map[string]*http.Client{}}

func dohCacheKey(s *Server) string {
	return s.DoHURL + "|" + s.ServerName + "|" + fmt.Sprint(s.InsecureTLS)
}

func cachedDoHClient(s *Server) *http.Client {
	if s.DoHURL == "" {
		return nil
	}
	key := dohCacheKey(s)
	dohPools.mu.RLock()
	defer dohPools.mu.RUnlock()
	return dohPools.m[key]
}

func storeDoHClient(s *Server, c *http.Client) {
	if s.DoHURL == "" {
		return
	}
	key := dohCacheKey(s)
	dohPools.mu.Lock()
	defer dohPools.mu.Unlock()
	dohPools.m[key] = c
}
