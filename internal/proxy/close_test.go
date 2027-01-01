package proxy

import (
	"context"
	"io"
	"net"
	"testing"
	"time"
)

// TestCloseDoesNotWaitForAnIdleClient covers the freeze on disconnect: a
// client that keeps its socket open used to hold the shutdown until the idle
// deadline - five minutes - because the handler waited for a read that never
// came. The window waited with it.
func TestCloseDoesNotWaitForAnIdleClient(t *testing.T) {
	// An origin that accepts and stays silent.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				time.Sleep(2 * time.Minute)
				c.Close()
			}(conn)
		}
	}()

	origin := ln.Addr().(*net.TCPAddr)

	srv := &Server{
		Kind: "socks5",
		Addr: "127.0.0.1:0",
		Dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, addr)
		},
	}
	if err := srv.Listen(); err != nil {
		t.Fatalf("listen: %v", err)
	}

	// Open a connection through the proxy and leave it idle. The target is
	// the origin above, not a well-known port: the test must not depend on
	// something outside the machine being reachable.
	client, err := net.Dial("tcp", srv.BoundAddr())
	if err != nil {
		t.Fatalf("dial the proxy: %v", err)
	}
	defer client.Close()
	if _, err := client.Write([]byte{0x05, 0x01, 0x00}); err != nil {
		t.Fatalf("greeting: %v", err)
	}
	var sel [2]byte
	if _, err := io.ReadFull(client, sel[:]); err != nil {
		t.Fatalf("selection: %v", err)
	}
	req := []byte{0x05, 0x01, 0x00, 0x01}
	req = append(req, origin.IP.To4()...)
	req = append(req, byte(origin.Port>>8), byte(origin.Port))
	if _, err := client.Write(req); err != nil {
		t.Fatalf("connect: %v", err)
	}
	var head [4]byte
	if _, err := io.ReadFull(client, head[:]); err != nil {
		t.Fatalf("reply: %v", err)
	}
	if head[1] != 0x00 {
		t.Fatalf("the proxy refused the connection: %d", head[1])
	}
	// The connection is open and idle now.

	start := time.Now()
	if err := srv.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("closing took %s; the idle connection held it up", elapsed)
	}
}
