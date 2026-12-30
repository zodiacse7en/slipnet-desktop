// Package sshx is the desktop engine's SSH layer. It performs a native Go SSH
// handshake on a stream handed to it by a tunnel backend and turns that
// session into a context-aware dialer, which is exactly what a SOCKS5 or HTTP
// front-end needs.
package sshx

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

// Cipher identifiers accepted by profiles, matching the Android picker.
const (
	CipherAES128GCM   = "aes-128-gcm"
	CipherChaCha20    = "chacha20"
	CipherAES128CTR   = "aes-128-ctr"
	CipherAES256GCM   = "aes-256-gcm"
)

// Options configures one SSH session.
type Options struct {
	User       string
	Password   string
	PrivateKey string // PEM, may be empty
	Passphrase string
	Host       string // used for the banner and the certificate fallback name
	Port       int
	Cipher     string
	Timeout    time.Duration
	KeepAlive  time.Duration
	Logf       func(format string, args ...any)
	// HostKeyCallback defaults to "accept and log", which is what the Android
	// client does; a verifier can be supplied to enforce TOFU instead.
	HostKeyCallback ssh.HostKeyCallback
}

// Client is an established SSH session.
type Client struct {
	conn   ssh.Conn
	client *ssh.Client
	opts   Options
	closed chan struct{}
	once   sync.Once
	mu     sync.Mutex
	errs   []error
}

// ErrNoAuth is returned when the profile carries neither a password nor a key.
var ErrNoAuth = errors.New("ssh: no credentials configured")

// cipherList translates a profile cipher into an x/crypto algorithm list.
//
// ChaCha20-Poly1305 is not implemented by golang.org/x/crypto/ssh, so profiles
// that ask for it fall back to AES-GCM; the engine logs the substitution once.
func cipherList(pref string) []string {
	switch strings.ToLower(strings.TrimSpace(pref)) {
	case CipherAES128CTR:
		return []string{"aes128-ctr"}
	case CipherAES256GCM:
		return []string{"aes256-gcm@openssh.com", "aes128-gcm@openssh.com"}
	case CipherChaCha20:
		return []string{"aes128-gcm@openssh.com", "aes256-gcm@openssh.com", "aes128-ctr"}
	default: // aes-128-gcm and anything unknown
		return []string{"aes128-gcm@openssh.com", "aes256-gcm@openssh.com", "aes128-ctr"}
	}
}

// Dial performs the handshake on stream. The caller owns stream and must close
// it if this returns an error.
func Dial(ctx context.Context, stream net.Conn, o Options) (*Client, error) {
	if o.User == "" {
		return nil, ErrNoAuth
	}
	logf := o.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}

	var auth []ssh.AuthMethod
	if o.PrivateKey != "" {
		signer, err := signerFromPEM([]byte(o.PrivateKey), []byte(o.Passphrase))
		if err != nil {
			return nil, fmt.Errorf("private key: %w", err)
		}
		auth = append(auth, ssh.PublicKeys(signer))
		logf("authenticating with a private key")
	}
	if o.Password != "" {
		auth = append(auth, ssh.Password(o.Password))
		// Some servers only accept the interactive variant of keyboard-echo.
		auth = append(auth, ssh.KeyboardInteractive(func(name, instruction string, questions []string, echos []bool) ([]string, error) {
			answers := make([]string, len(questions))
			for i := range questions {
				answers[i] = o.Password
			}
			return answers, nil
		}))
		logf("authenticating with a password")
	}
	if len(auth) == 0 {
		return nil, ErrNoAuth
	}

	conf := &ssh.ClientConfig{
		User:            o.User,
		Auth:            auth,
		Timeout:         o.Timeout,
		BannerCallback: func(message string) error {
			if msg := strings.TrimSpace(message); msg != "" {
				logf("server banner: %s", msg)
			}
			return nil
		},
		HostKeyCallback: o.HostKeyCallback,
	}
	if conf.HostKeyCallback == nil {
		conf.HostKeyCallback = func(hostname string, remote net.Addr, key ssh.PublicKey) error {
			logf("host key accepted (%s, %s)", key.Type(), ssh.FingerprintSHA256(key))
			return nil
		}
	}
	if names := cipherList(o.Cipher); len(names) > 0 {
		conf.Config.Ciphers = names
	}

	cconn, chans, reqs, err := ssh.NewClientConn(stream, o.addr(), conf)
	if err != nil {
		return nil, fmt.Errorf("ssh handshake: %w", err)
	}
	client := ssh.NewClient(cconn, chans, reqs)
	c := &Client{
		conn:   cconn,
		client: client,
		opts:   o,
		closed: make(chan struct{}),
	}

	if o.KeepAlive > 0 {
		go c.keepAlive(o.KeepAlive)
	}
	return c, nil
}

func (o Options) addr() string {
	if o.Port == 0 {
		return net.JoinHostPort(o.Host, "22")
	}
	return net.JoinHostPort(o.Host, fmt.Sprint(o.Port))
}

// keepAlive sends a global request that well-known servers will not forward, so
// the round trip is pure keepalive and also detects dead tunnels quickly.
func (c *Client) keepAlive(interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-c.closed:
			return
		case <-t.C:
			_, _, err := c.conn.SendRequest("keepalive@openssh.com", true, nil)
			if err != nil {
				c.mu.Lock()
				c.errs = append(c.errs, err)
				c.mu.Unlock()
				return
			}
		}
	}
}

// DialContext opens a direct-tcpip channel to addr. It satisfies proxy.Dialer.
func (c *Client) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	if network == "udp" {
		return nil, errors.New("ssh: UDP forwarding is not supported by the tunnel transports")
	}
	type result struct {
		conn net.Conn
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		conn, err := c.client.Dial(network, addr)
		ch <- result{conn, err}
	}()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case r := <-ch:
		if r.err != nil {
			return nil, fmt.Errorf("ssh forward to %s: %w", addr, r.err)
		}
		return r.conn, nil
	}
}

// LocalVersion reports the client version string sent during KEX, handy in logs.
func (c *Client) LocalVersion() string { return "SlipNet-Desktop-Go" }

// Close terminates the session.
func (c *Client) Close() error {
	var err error
	c.once.Do(func() {
		close(c.closed)
		err = c.client.Close()
	})
	return err
}

// Err returns the first background failure, if any.
func (c *Client) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.errs) == 0 {
		return nil
	}
	return c.errs[0]
}

// signerFromPEM parses an unencrypted or passphrase-protected key.
func signerFromPEM(pemBytes, passphrase []byte) (ssh.Signer, error) {
	signer, err := ssh.ParsePrivateKey(pemBytes)
	if err == nil {
		return signer, nil
	}
	var ppErr *ssh.PassphraseMissingError
	if errors.As(err, &ppErr) {
		return ssh.ParsePrivateKeyWithPassphrase(pemBytes, passphrase)
	}
	return nil, err
}

// fingerprint renders an SSH host key the way OpenSSH does.
func fingerprint(key []byte) string {
	// The wire-format blob is hashed with SHA-256 and base64 encoded.
	sum := sha256Sum(key)
	return "SHA256:" + base64Raw(sum)
}
