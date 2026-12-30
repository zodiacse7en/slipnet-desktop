package transport

import (
	"bufio"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

// TestWsAcceptVector pins the handshake against the worked example in RFC 6455 §1.3.
func TestWsAcceptVector(t *testing.T) {
	const key = "dGhlIHNhbXBsZSBub25jZQ=="
	const want = "s3pPLMBiTxaQ9kYGzzhZRbK+xOo="
	if got := wsAccept(key); got != want {
		t.Fatalf("wsAccept(%q) = %q, want %q", key, got, want)
	}
}

func TestHeaderLookupIsCaseInsensitive(t *testing.T) {
	h := &httpHeader{Header: map[string]string{"upgrade": "websocket"}}
	if got := h.Get("Upgrade"); got != "websocket" {
		t.Errorf("Get(Upgrade) = %q", got)
	}
	if got := h.Get("Missing-Header"); got != "" {
		t.Errorf("Get of an absent header = %q", got)
	}
}

func TestReadResponseStatus(t *testing.T) {
	raw := "HTTP/1.1 101 Switching Protocols\r\n" +
		"Upgrade: websocket\r\n" +
		"Sec-WebSocket-Accept: s3pPLMBiTxaQ9kYGzzhZRbK+xOo=\r\n" +
		"\r\n" +
		"body-bytes"
	src := bufio.NewReader(strings.NewReader(raw))
	resp, err := httpReadResponse(src)
	if err != nil {
		t.Fatalf("httpReadResponse: %v", err)
	}
	if resp.StatusCode != 101 {
		t.Errorf("status = %d", resp.StatusCode)
	}
	if got := resp.Get("sec-WEBSOCKET-accept"); got != "s3pPLMBiTxaQ9kYGzzhZRbK+xOo=" {
		t.Errorf("accept header = %q", got)
	}
	if got := resp.Get("Proxy-Agent"); got != "" {
		t.Errorf("absent header = %q", got)
	}
	// The reader must be left at the first body byte, so a tunnelled stream can
	// still be read after the handshake.
	rest, err := io.ReadAll(src)
	if err != nil || string(rest) != "body-bytes" {
		t.Errorf("body after the headers = %q, err = %v", rest, err)
	}
}

func TestReadResponseRejectsGarbage(t *testing.T) {
	for _, in := range []string{"", "garbage\r\n", "HTTP/1.1 abc Bad\r\n", "HTTP\r\n"} {
		if _, err := httpReadResponse(bufio.NewReader(strings.NewReader(in))); err == nil {
			t.Errorf("malformed status line accepted: %q", in)
		}
	}
}

// wsPair returns two buffered ends of a loopback connection.
func wsPair(t *testing.T) (*WSConn, *WSConn) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	type accepted struct {
		c   net.Conn
		err error
	}
	ch := make(chan accepted, 1)
	go func() {
		c, err := ln.Accept()
		ch <- accepted{c, err}
	}()
	client, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	got := <-ch
	if got.err != nil {
		t.Fatalf("accept: %v", got.err)
	}
	client.SetDeadline(time.Now().Add(5 * time.Second))
	got.c.SetDeadline(time.Now().Add(5 * time.Second))
	t.Cleanup(func() {
		client.Close()
		got.c.Close()
	})
	return &WSConn{conn: client, br: bufio.NewReader(client)},
		&WSConn{conn: got.c, br: bufio.NewReader(got.c)}
}

func TestFrameRoundTrip(t *testing.T) {
	client, server := wsPair(t)

	if err := server.writeFrame(0x2, []byte("hello")); err != nil {
		t.Fatalf("server write: %v", err)
	}
	buf := make([]byte, 8)
	n, err := client.Read(buf)
	if err != nil {
		t.Fatalf("client read: %v", err)
	}
	if string(buf[:n]) != "hello" {
		t.Fatalf("client read %q", buf[:n])
	}

	// The reverse direction proves the mask bit is honoured: client frames must
	// be masked, and the server side has to unmask them.
	if err := client.writeFrame(0x1, []byte("ping")); err != nil {
		t.Fatalf("client write: %v", err)
	}
	n, err = server.Read(buf)
	if err != nil {
		t.Fatalf("server read: %v", err)
	}
	if string(buf[:n]) != "ping" {
		t.Fatalf("server read %q", buf[:n])
	}
}

func TestClientFramesAreMasked(t *testing.T) {
	client, server := wsPair(t)
	raw := make([]byte, 64)
	done := make(chan int, 1)
	go func() {
		n, _ := server.conn.Read(raw)
		done <- n
	}()
	if err := client.writeFrame(0x2, []byte("abc")); err != nil {
		t.Fatalf("write: %v", err)
	}
	n := <-done
	if n < 6 {
		t.Fatalf("only %d bytes on the wire", n)
	}
	if raw[0]&0x80 == 0 {
		t.Error("the FIN bit must be set on a single-frame message")
	}
	if raw[1]&0x80 == 0 {
		t.Error("client-to-server frames must be masked (RFC 6455 5.1)")
	}
	if got := raw[1] & 0x7f; got != 3 {
		t.Errorf("payload length = %d, want 3", got)
	}
}

func TestCloseFrameEndsTheStream(t *testing.T) {
	client, server := wsPair(t)
	if err := server.writeFrame(0x8, nil); err != nil {
		t.Fatalf("write close: %v", err)
	}
	buf := make([]byte, 16)
	if _, err := client.Read(buf); err != io.EOF {
		t.Fatalf("read after close: %v, want io.EOF", err)
	}
}
