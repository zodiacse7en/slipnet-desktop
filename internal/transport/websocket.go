package transport

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
)

// wsGUID is the fixed magic value from RFC 6455 section 1.3.
const wsGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

// WSConn adapts a WebSocket connection to net.Conn, which is what lets the SSH
// client (and anything else) run over a CDN WebSocket facade unchanged.
type WSConn struct {
	conn net.Conn
	br   *bufio.Reader

	// wmu guards frame emission so concurrent writers cannot interleave the
	// header and the payload of one frame.
	wmu sync.Mutex

	// pending holds the unread part of the current data frame.
	pending []byte
	// gather accumulates continuation frames.
	gather []byte

	closeSent bool
}

// DialWebSocket performs the client upgrade handshake on an established stream.
func DialWebSocket(ctx context.Context, conn net.Conn, host, path string, extra map[string]string) (*WSConn, error) {
	if path == "" {
		path = "/"
	}
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	keyBytes := make([]byte, 16)
	if _, err := rand.Read(keyBytes); err != nil {
		return nil, err
	}
	key := base64.StdEncoding.EncodeToString(keyBytes)

	var req strings.Builder
	req.WriteString("GET " + path + " HTTP/1.1\r\n")
	req.WriteString("Host: " + host + "\r\n")
	req.WriteString("Upgrade: websocket\r\n")
	req.WriteString("Connection: Upgrade\r\n")
	req.WriteString("Sec-WebSocket-Key: " + key + "\r\n")
	req.WriteString("Sec-WebSocket-Version: 13\r\n")
	// Browser-like headers make the upgrade look like ordinary web traffic.
	req.WriteString("User-Agent: Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0 Safari/537.36\r\n")
	req.WriteString("Accept-Encoding: gzip, deflate, br\r\n")
	req.WriteString("Accept-Language: en-US,en;q=0.9\r\n")
	for k, v := range extra {
		if strings.EqualFold(k, "host") || isReservedUpgradeHeader(k) {
			continue
		}
		req.WriteString(k + ": " + v + "\r\n")
	}
	req.WriteString("\r\n")

	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	} else {
		_ = conn.SetDeadline(time.Now().Add(20 * time.Second))
	}
	if _, err := conn.Write([]byte(req.String())); err != nil {
		return nil, fmt.Errorf("websocket upgrade request: %w", err)
	}

	br := bufio.NewReader(conn)
	resp, err := httpReadResponse(br)
	if err != nil {
		return nil, fmt.Errorf("websocket upgrade response: %w", err)
	}
	if resp.StatusCode != 101 {
		return nil, fmt.Errorf("websocket upgrade rejected: HTTP %d %s", resp.StatusCode, resp.Status)
	}
	want := wsAccept(key)
	if got := resp.Get("Sec-WebSocket-Accept"); !strings.EqualFold(strings.TrimSpace(got), want) {
		return nil, errors.New("websocket upgrade: bad Sec-WebSocket-Accept (proxy did not forward the handshake)")
	}
	_ = conn.SetDeadline(time.Time{})
	return &WSConn{conn: conn, br: br}, nil
}

func isReservedUpgradeHeader(k string) bool {
	switch strings.ToLower(k) {
	case "upgrade", "connection", "sec-websocket-key", "sec-websocket-version", "sec-websocket-extensions":
		return true
	}
	return false
}

func wsAccept(key string) string {
	h := sha1.Sum([]byte(key + wsGUID))
	return base64.StdEncoding.EncodeToString(h[:])
}

// Get returns a response header by name, case-insensitively.
func (h *httpHeader) Get(name string) string { return h.Header[strings.ToLower(name)] }

// httpHeader is the tiny response type used for the upgrade handshake.
type httpHeader struct {
	Status     string
	StatusCode int
	Header     map[string]string
}

func (h *httpHeader) Get(k string) string { return h.Header[strings.ToLower(k)] }

func httpReadResponse(br *bufio.Reader) (*httpHeader, error) {
	line, err := br.ReadString('\n')
	if err != nil {
		return nil, err
	}
	parts := strings.SplitN(strings.TrimSpace(line), " ", 3)
	if len(parts) < 2 {
		return nil, fmt.Errorf("malformed status line %q", strings.TrimSpace(line))
	}
	code, err := strconv.Atoi(parts[1])
	if err != nil {
		return nil, fmt.Errorf("malformed status code %q", parts[1])
	}
	resp := &httpHeader{Status: line, StatusCode: code, Header: map[string]string{}}
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			return nil, err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			return resp, nil
		}
		i := strings.IndexByte(line, ':')
		if i <= 0 {
			continue
		}
		k := strings.ToLower(strings.TrimSpace(line[:i]))
		v := strings.TrimSpace(line[i+1:])
		if prev, ok := resp.Header[k]; ok {
			v = prev + ", " + v
		}
		resp.Header[k] = v
	}
}

// Read returns the payload of data frames, transparently answering pings and
// stopping at a close frame.
func (c *WSConn) Read(b []byte) (int, error) {
	for len(c.pending) == 0 {
		fin, opcode, payload, err := c.readFrame()
		if err != nil {
			return 0, err
		}
		switch opcode {
		case 0x0, 0x2, 0x1: // continuation, binary, text
			if opcode != 0x0 {
				c.gather = c.gather[:0]
			}
			c.gather = append(c.gather, payload...)
			if !fin {
				continue // wait for the rest of the message
			}
			c.pending = c.gather
			c.gather = nil
		case 0x8: // close
			c.pending = nil
			return 0, io.EOF
		case 0x9: // ping -> pong
			_ = c.writeFrame(0xa, payload)
		case 0xa: // unsolicited pong
		default:
			return 0, fmt.Errorf("websocket: unexpected opcode 0x%02x", opcode)
		}
	}
	n := copy(b, c.pending)
	c.pending = c.pending[n:]
	return n, nil
}

// Write sends one binary frame containing the full payload.
func (c *WSConn) Write(b []byte) (int, error) {
	if err := c.writeFrame(0x2, b); err != nil {
		return 0, err
	}
	return len(b), nil
}

func (c *WSConn) readFrame() (bool, byte, []byte, error) {
	var head [2]byte
	if _, err := io.ReadFull(c.br, head[:]); err != nil {
		return false, 0, nil, err
	}
	fin := head[0]&0x80 != 0
	opcode := head[0] & 0x0f
	masked := head[1]&0x80 != 0
	length := int64(head[1] & 0x7f)
	switch length {
	case 126:
		var ext [2]byte
		if _, err := io.ReadFull(c.br, ext[:]); err != nil {
			return false, 0, nil, err
		}
		length = int64(binary.BigEndian.Uint16(ext[:]))
	case 127:
		var ext [8]byte
		if _, err := io.ReadFull(c.br, ext[:]); err != nil {
			return false, 0, nil, err
		}
		length = int64(binary.BigEndian.Uint64(ext[:]))
		if length < 0 || length > 1<<26 {
			return false, 0, nil, errors.New("websocket: frame too large")
		}
	}
	var key [4]byte
	if masked {
		if _, err := io.ReadFull(c.br, key[:]); err != nil {
			return false, 0, nil, err
		}
	}
	if length > 1<<26 {
		return false, 0, nil, errors.New("websocket: frame too large")
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(c.br, payload); err != nil {
		return false, 0, nil, err
	}
	if masked {
		for i := range payload {
			payload[i] ^= key[i%4]
		}
	}
	return fin, opcode, payload, nil
}

func (c *WSConn) writeFrame(opcode byte, payload []byte) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()

	var head [14]byte
	head[0] = 0x80 | opcode
	n := len(payload)
	off := 2
	switch {
	case n < 126:
		head[1] = byte(n)
	case n < 1<<16:
		head[1] = 126
		binary.BigEndian.PutUint16(head[2:4], uint16(n))
		off = 4
	default:
		head[1] = 127
		binary.BigEndian.PutUint64(head[2:10], uint64(n))
		off = 10
	}
	var key [4]byte
	if _, err := rand.Read(key[:]); err != nil {
		return err
	}
	copy(head[off:off+4], key[:])
	off += 4
	head[1] |= 0x80 // clients must mask

	if _, err := c.conn.Write(head[:off]); err != nil {
		return err
	}
	if n == 0 {
		return nil
	}
	masked := make([]byte, n)
	for i := 0; i < n; i++ {
		masked[i] = payload[i] ^ key[i%4]
	}
	_, err := c.conn.Write(masked)
	return err
}

// Close sends a close frame and tears the underlying stream down.
func (c *WSConn) Close() error {
	c.wmu.Lock()
	if !c.closeSent {
		c.closeSent = true
		_ = c.writeCloseLocked()
	}
	c.wmu.Unlock()
	return c.conn.Close()
}

// writeCloseLocked emits a normal-closure frame. The caller holds wmu, and the
// frame is tiny so it is assembled inline instead of via writeFrame.
func (c *WSConn) writeCloseLocked() error {
	payload := []byte{0x03, 0xe8} // status 1000: normal closure
	var head [6]byte
	head[0] = 0x80 | 0x8
	head[1] = byte(len(payload)) | 0x80
	var key [4]byte
	if _, err := rand.Read(key[:]); err != nil {
		return err
	}
	copy(head[2:6], key[:])
	out := append(head[:6], payload...)
	for i := range out[6:] {
		out[6+i] ^= key[i%4]
	}
	_, err := c.conn.Write(out)
	return err
}

// LocalAddr, RemoteAddr and the deadline setters keep WSConn a net.Conn.
func (c *WSConn) LocalAddr() net.Addr                { return c.conn.LocalAddr() }
func (c *WSConn) RemoteAddr() net.Addr                { return c.conn.RemoteAddr() }
func (c *WSConn) SetDeadline(t time.Time) error       { return c.conn.SetDeadline(t) }
func (c *WSConn) SetReadDeadline(t time.Time) error   { return c.conn.SetReadDeadline(t) }
func (c *WSConn) SetWriteDeadline(t time.Time) error  { return c.conn.SetWriteDeadline(t) }
