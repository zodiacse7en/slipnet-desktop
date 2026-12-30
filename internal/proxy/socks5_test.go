package proxy

import (
	"context"
	"io"
	"net"
	"sync/atomic"
	"testing"
	"time"
)

// startOrigin runs a minimal TCP peer that answers "ping" with "pong" and
// closes. It stands in for the destination behind the proxy.
func startOrigin(t *testing.T, greeting string) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("origin listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				_ = c.SetDeadline(time.Now().Add(5 * time.Second))
				if greeting != "" {
					_, _ = c.Write([]byte(greeting))
				}
				buf := make([]byte, 64)
				n, err := c.Read(buf)
				if err != nil && n == 0 {
					return
				}
				_, _ = c.Write(buf[:n])
			}(conn)
		}
	}()
	return ln.Addr().String()
}

func TestSocks5ConnectRelaysBothDirections(t *testing.T) {
	origin := startOrigin(t, "hi")
	var dialed int32
	srv := &Server{
		Kind: "socks5",
		Addr: "127.0.0.1:0",
		Dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
			atomic.AddInt32(&dialed, 1)
			if network == "" {
				t.Error("the proxy dialled without a network")
			}
			if addr != origin {
				t.Errorf("dial target = %q, want %q", addr, origin)
			}
			return (&net.Dialer{}).DialContext(ctx, network, addr)
		},
	}
	if err := srv.Listen(); err != nil {
		t.Fatalf("proxy listen: %v", err)
	}
	defer srv.Close()

	conn, err := SocksDial(context.Background(), srv.BoundAddr(), "", "", origin)
	if err != nil {
		t.Fatalf("socks dial: %v", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))

	got := make([]byte, 2)
	if _, err := io.ReadFull(conn, got); err != nil {
		t.Fatalf("read greeting: %v", err)
	}
	if string(got) != "hi" {
		t.Fatalf("greeting = %q", got)
	}
	if _, err := conn.Write([]byte("payload")); err != nil {
		t.Fatalf("write: %v", err)
	}
	echoed := make([]byte, 7)
	if _, err := io.ReadFull(conn, echoed); err != nil {
		t.Fatalf("read echo: %v", err)
	}
	if string(echoed) != "payload" {
		t.Fatalf("echo = %q", echoed)
	}

	if n := atomic.LoadInt32(&dialed); n != 1 {
		t.Errorf("the proxy dialled %d times, want 1", n)
	}
	snap := srv.Counters.Load()
	if snap.Total < 1 {
		t.Errorf("the proxy counted no sessions: %+v", snap)
	}
	if snap.Up < 5 || snap.Down < 5 {
		t.Errorf("byte counters look wrong: up=%d down=%d", snap.Up, snap.Down)
	}
}

func TestSocks5Credentials(t *testing.T) {
	origin := startOrigin(t, "")
	srv := &Server{
		Kind: "socks5",
		Addr: "127.0.0.1:0",
		User: "slip",
		Pass: "secret",
		Dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, addr)
		},
	}
	if err := srv.Listen(); err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer srv.Close()

	if _, err := SocksDial(context.Background(), srv.BoundAddr(), "slip", "wrong", origin); err == nil {
		t.Error("a bad password must be rejected")
	}
	conn, err := SocksDial(context.Background(), srv.BoundAddr(), "slip", "secret", origin)
	if err != nil {
		t.Fatalf("authenticated dial: %v", err)
	}
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := conn.Write([]byte("x")); err != nil {
		t.Fatalf("write: %v", err)
	}
	buf := make([]byte, 1)
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatalf("read: %v", err)
	}
	_ = conn.Close()
}

func TestSocks5RefusesUnsupportedCommands(t *testing.T) {
	srv := &Server{
		Kind: "socks5",
		Addr: "127.0.0.1:0",
		Dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return nil, context.Canceled
		},
	}
	if err := srv.Listen(); err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer srv.Close()

	// BIND (command 0x02) is not implemented and must fail cleanly rather than
	// hang the client.
	conn, err := net.Dial("tcp", srv.BoundAddr())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := conn.Write([]byte{0x05, 0x01, 0x00}); err != nil {
		t.Fatalf("greeting: %v", err)
	}
	hello := make([]byte, 2)
	if _, err := io.ReadFull(conn, hello); err != nil {
		t.Fatalf("method selection: %v", err)
	}
	if _, err := conn.Write([]byte{0x05, 0x02, 0x00, 0x01, 127, 0, 0, 1, 0, 80}); err != nil {
		t.Fatalf("bind request: %v", err)
	}
	reply := make([]byte, 8)
	n, err := conn.Read(reply)
	if (err != nil && n == 0) || n == 0 {
		// Closing the connection is a refusal too; what must not happen is a
		// hang or a silent success.
		return
	}
	if reply[1] == 0x00 {
		t.Error("BIND was accepted, but the proxy only implements CONNECT")
	}
}

func TestHTTPConnectTunnel(t *testing.T) {
	origin := startOrigin(t, "welcome")
	srv := &Server{
		Kind: "http",
		Addr: "127.0.0.1:0",
		Dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, addr)
		},
	}
	if err := srv.Listen(); err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer srv.Close()

	conn, err := net.Dial("tcp", srv.BoundAddr())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := conn.Write([]byte("CONNECT " + origin + " HTTP/1.1\r\nHost: " + origin + "\r\n\r\n")); err != nil {
		t.Fatalf("connect request: %v", err)
	}
	head := make([]byte, len("HTTP/1.1 200 "))
	if _, err := io.ReadFull(conn, head); err != nil {
		t.Fatalf("status line: %v", err)
	}
	if string(head) != "HTTP/1.1 200 " {
		t.Fatalf("proxy answered %q", head)
	}
	// Drain the rest of the response headers, then the tunnel carries the origin
	// greeting.
	buf := make([]byte, 1)
	var header []byte
	for {
		n, err := conn.Read(buf)
		if err != nil || n == 0 {
			t.Fatalf("headers: %v", err)
		}
		header = append(header, buf[0])
		if len(header) >= 4 && string(header[len(header)-4:]) == "\r\n\r\n" {
			break
		}
		if len(header) > 512 {
			t.Fatal("the proxy never finished its CONNECT response")
		}
	}
	greeting := make([]byte, len("welcome"))
	if _, err := io.ReadFull(conn, greeting); err != nil {
		t.Fatalf("greeting through the tunnel: %v", err)
	}
	if string(greeting) != "welcome" {
		t.Fatalf("greeting = %q", greeting)
	}
}

func TestCountersAccounting(t *testing.T) {
	c := &Counters{}
	snap := c.Load()
	if snap.Up != 0 || snap.Active != 0 {
		t.Fatalf("fresh counters are not zero: %+v", snap)
	}
	c.Up.Add(10)
	c.Down.Add(4)
	c.Failures.Add(1)
	snap = c.Load()
	if snap.Up != 10 || snap.Down != 4 || snap.Failures != 1 {
		t.Fatalf("counters: %+v", snap)
	}
	c.Reset()
	if got := c.Load(); got.Up != 0 || got.Failures != 0 {
		t.Fatalf("reset left %+v", got)
	}
}
