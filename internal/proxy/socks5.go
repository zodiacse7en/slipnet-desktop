package proxy

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"time"
)

// SOCKS5 reply codes (RFC 1928 section 6).
const (
	socksGranted             = 0x00
	socksFailure             = 0x01
	socksNotAllowed          = 0x02
	socksNetworkUnreach      = 0x03
	socksHostUnreach         = 0x04
	socksRefused             = 0x05
	socksTTLExpired          = 0x06
	socksCmdUnsupported      = 0x07
	socksAddrTypeUnsupported = 0x08
)

// handleSOCKS5 speaks RFC 1928 with optional RFC 1929 username/password auth.
func (s *Server) handleSOCKS5(client net.Conn) {
	defer client.Close()
	_ = client.SetDeadline(time.Now().Add(30 * time.Second))

	var head [2]byte
	if _, err := io.ReadFull(client, head[:]); err != nil {
		return
	}
	if head[0] != 0x05 {
		_, _ = client.Write([]byte{0x05, 0xff})
		return
	}
	nmethods := int(head[1])
	if nmethods == 0 {
		_, _ = client.Write([]byte{0x05, 0xff})
		return
	}
	methods := make([]byte, nmethods)
	if _, err := io.ReadFull(client, methods); err != nil {
		return
	}

	chosen := byte(0xff)
	if s.User != "" {
		if bytes.IndexByte(methods, 0x02) >= 0 {
			chosen = 0x02
		}
	} else if bytes.IndexByte(methods, 0x00) >= 0 {
		chosen = 0x00
	}
	if chosen == 0xff {
		_, _ = client.Write([]byte{0x05, 0xff})
		return
	}
	if _, err := client.Write([]byte{0x05, chosen}); err != nil {
		return
	}

	if chosen == 0x02 {
		if !s.authenticate(client) {
			_, _ = client.Write([]byte{0x01, 0x01})
			return
		}
		if _, err := client.Write([]byte{0x01, 0x00}); err != nil {
			return
		}
	}

	var req [4]byte
	if _, err := io.ReadFull(client, req[:]); err != nil {
		return
	}
	if req[0] != 0x05 {
		s.reply(client, socksFailure, "", 0)
		return
	}
	host, port, err := readAddress(client, req[3])
	if err != nil {
		s.reply(client, socksAddrTypeUnsupported, "", 0)
		return
	}
	target := net.JoinHostPort(host, strconv.Itoa(port))

	switch req[1] {
	case 0x01:
		s.connect(client, target)
	case 0x03:
		s.associate(client, host, port)
	default:
		s.reply(client, socksCmdUnsupported, "", 0)
		s.report("tcp", target, ErrUnsupported)
	}
}

func (s *Server) authenticate(client net.Conn) bool {
	var v [1]byte
	if _, err := io.ReadFull(client, v[:]); err != nil || v[0] != 0x01 {
		return false
	}
	readStr := func() (string, bool) {
		var l [1]byte
		if _, err := io.ReadFull(client, l[:]); err != nil {
			return "", false
		}
		buf := make([]byte, l[0])
		if _, err := io.ReadFull(client, buf); err != nil {
			return "", false
		}
		return string(buf), true
	}
	user, ok := readStr()
	if !ok {
		return false
	}
	pass, ok := readStr()
	if !ok {
		return false
	}
	return user == s.User && pass == s.Pass
}

// readAddress parses ATYP/ADDR/PORT.
func readAddress(r io.Reader, atyp byte) (string, int, error) {
	switch atyp {
	case 0x01:
		var b [6]byte
		if _, err := io.ReadFull(r, b[:]); err != nil {
			return "", 0, err
		}
		return net.IP(b[:4]).String(), int(binary.BigEndian.Uint16(b[4:])), nil
	case 0x03:
		var l [1]byte
		if _, err := io.ReadFull(r, l[:]); err != nil {
			return "", 0, err
		}
		name := make([]byte, l[0])
		if _, err := io.ReadFull(r, name); err != nil {
			return "", 0, err
		}
		var p [2]byte
		if _, err := io.ReadFull(r, p[:]); err != nil {
			return "", 0, err
		}
		return string(name), int(binary.BigEndian.Uint16(p[:])), nil
	case 0x04:
		var b [18]byte
		if _, err := io.ReadFull(r, b[:]); err != nil {
			return "", 0, err
		}
		return net.IP(b[:16]).String(), int(binary.BigEndian.Uint16(b[16:])), nil
	default:
		return "", 0, fmt.Errorf("unknown address type 0x%02x", atyp)
	}
}

// writeAddress appends a SOCKS5 ATYP/ADDR/PORT triple.
func writeAddress(buf *bytes.Buffer, host string, port int) {
	var p [2]byte
	binary.BigEndian.PutUint16(p[:], uint16(port))
	if ip := net.ParseIP(host); ip != nil {
		if v4 := ip.To4(); v4 != nil {
			buf.WriteByte(0x01)
			buf.Write(v4)
		} else {
			buf.WriteByte(0x04)
			buf.Write(ip.To16())
		}
	} else if len(host) <= 255 {
		buf.WriteByte(0x03)
		buf.WriteByte(byte(len(host)))
		buf.WriteString(host)
	} else {
		buf.WriteByte(0x01)
		buf.Write(net.IPv4zero.To4())
	}
	buf.Write(p[:])
}

func (s *Server) reply(c net.Conn, code byte, host string, port int) {
	buf := bytes.NewBuffer(make([]byte, 0, 26))
	buf.WriteByte(0x05)
	buf.WriteByte(code)
	buf.WriteByte(0x00)
	writeAddress(buf, host, port)
	_, _ = c.Write(buf.Bytes())
}

func (s *Server) connect(client net.Conn, target string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	up, err := s.Dial(ctx, "tcp", target)
	if err != nil {
		s.reply(client, codeForError(err), "", 0)
		s.report("tcp", target, err)
		return
	}
	// The upstream connection belongs to this relay: it is closed when the
	// relay ends, and when the server shuts down. Without the second part a
	// shutdown would wait for a read that never comes back.
	defer up.Close()
	upDone := make(chan struct{})
	defer close(upDone)
	go func() {
		select {
		case <-s.closed:
			_ = up.Close()
		case <-upDone:
		}
	}()

	_ = up.SetDeadline(time.Time{})
	bhost, bport := splitHostPort(up.LocalAddr().String())
	s.reply(client, socksGranted, bhost, bport)
	s.report("tcp", target, nil)

	s.Counters.Active.Add(1)
	s.Counters.Total.Add(1)
	defer s.Counters.Active.Add(-1)

	setDeadlines(client, up)
	relay(client, up, &s.Counters.Up, &s.Counters.Down)
}

func codeForError(err error) byte {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return socksFailure
	case errors.Is(err, ErrUnsupported):
		return socksCmdUnsupported
	default:
		return socksHostUnreach
	}
}

// associate implements UDP ASSOCIATE. The DNS tunnel transports carry streams
// only, so datagrams are sent straight from the machine; that is why the mode
// is opt-in in Settings and is labelled "not tunneled" in the UI.
func (s *Server) associate(client net.Conn, host string, port int) {
	clientAddr := net.JoinHostPort(host, strconv.Itoa(port))
	if !s.AllowUDP {
		s.reply(client, socksCmdUnsupported, "", 0)
		s.report("udp", clientAddr, ErrUnsupported)
		return
	}
	udp, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4zero})
	if err != nil {
		s.reply(client, socksFailure, "", 0)
		return
	}
	ua := udp.LocalAddr().(*net.UDPAddr)
	s.reply(client, socksGranted, "0.0.0.0", ua.Port)
	s.report("udp", clientAddr, nil)
	s.Counters.Total.Add(1)

	done := make(chan struct{})
	go func() {
		// The control connection going away ends the association.
		buf := make([]byte, 1024)
		for {
			if _, err := client.Read(buf); err != nil {
				close(done)
				return
			}
		}
	}()
	_ = udp.SetDeadline(time.Now().Add(5 * time.Minute))
	s.relayUDP(udp, clientAddr, done)
	_ = udp.Close()
	_ = client.Close()
}

func (s *Server) relayUDP(udp *net.UDPConn, clientAddr string, done <-chan struct{}) {
	peer, err := net.ResolveUDPAddr("udp", clientAddr)
	if err != nil {
		return
	}
	// Targets we have already sent a datagram to, so that only their replies
	// are relayed back. Without this the relay becomes an open amplifier.
	known := map[string]bool{}
	buf := make([]byte, 65535)
	for {
		select {
		case <-done:
			return
		default:
		}
		n, src, err := udp.ReadFromUDP(buf)
		if err != nil {
			return
		}
		if n < 5 {
			continue
		}
		if src.IP.Equal(peer.IP) && src.Port == peer.Port {
			if buf[3] != 0 {
				continue // fragments are not supported
			}
			body := buf[4:]
			host, port, perr := readAddress(bytes.NewReader(body), body[0])
			if perr != nil {
				continue
			}
			target, terr := resolveUDPAddr(host, port)
			if terr != nil {
				continue
			}
			dgram := framedPayload(body, body[0])
			if len(dgram) == 0 {
				continue
			}
			if _, err := udp.WriteToUDP(dgram, target); err != nil {
				continue
			}
			known[target.String()] = true
			s.Counters.Up.Add(int64(len(dgram)))
			continue
		}
		if !known[src.String()] {
			continue
		}
		var frame bytes.Buffer
		frame.Write([]byte{0x00, 0x00, 0x00})
		writeAddress(&frame, src.IP.String(), src.Port)
		frame.Write(buf[:n])
		if _, err := udp.WriteToUDP(frame.Bytes(), peer); err != nil {
			return
		}
		s.Counters.Down.Add(int64(n))
	}
}

func resolveUDPAddr(host string, port int) (*net.UDPAddr, error) {
	if ip := net.ParseIP(host); ip != nil {
		return &net.UDPAddr{IP: ip, Port: port}, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil || len(addrs) == 0 {
		return nil, fmt.Errorf("resolve %q: %w", host, err)
	}
	return &net.UDPAddr{IP: addrs[0].IP, Port: port}, nil
}

// addrLen returns the wire length of an ATYP/ADDR pair (without the port).
func addrLen(b []byte) int {
	if len(b) == 0 {
		return 1
	}
	switch b[0] {
	case 0x01:
		return 5
	case 0x03:
		if len(b) < 2 {
			return 2
		}
		return 2 + int(b[1])
	case 0x04:
		return 17
	}
	return 1
}

// framedPayload returns the datagram body of a SOCKS5 UDP frame. b starts at
// the ATYP octet: the address plus the two port octets precede the payload.
func framedPayload(b []byte, atyp byte) []byte {
	off := addrLen(b) + 2
	if off > len(b) {
		return nil
	}
	return b[off:]
}

func splitHostPort(addr string) (string, int) {
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return addr, 0
	}
	pn, _ := strconv.Atoi(portStr)
	return host, pn
}

// SocksDial opens target through a SOCKS5 server: greeting, optional RFC 1929
// auth, then CONNECT. The returned conn is ready to carry data.
func SocksDial(ctx context.Context, proxyAddr, user, pass, target string) (net.Conn, error) {
	d := net.Dialer{Timeout: 15 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", proxyAddr)
	if err != nil {
		return nil, err
	}
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	} else {
		_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	}
	host, portStr, err := net.SplitHostPort(target)
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("target %q: %w", target, err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 0 || port > 65535 {
		_ = conn.Close()
		return nil, fmt.Errorf("invalid target port %q", portStr)
	}

	greeting := []byte{0x05, 0x01, 0x00}
	if user != "" {
		greeting = []byte{0x05, 0x02, 0x00, 0x02}
	}
	if _, err := conn.Write(greeting); err != nil {
		_ = conn.Close()
		return nil, err
	}
	var sel [2]byte
	if _, err := io.ReadFull(conn, sel[:]); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("socks greeting: %w", err)
	}
	if sel[0] != 0x05 {
		_ = conn.Close()
		return nil, fmt.Errorf("socks greeting: unexpected version 0x%02x", sel[0])
	}
	switch sel[1] {
	case 0x00:
	case 0x02:
		if user == "" {
			_ = conn.Close()
			return nil, errors.New("socks: server requires credentials but the profile has none")
		}
		msg := []byte{0x01, byte(len(user))}
		msg = append(msg, user...)
		msg = append(msg, byte(len(pass)))
		msg = append(msg, pass...)
		if _, err := conn.Write(msg); err != nil {
			_ = conn.Close()
			return nil, err
		}
		var st [2]byte
		if _, err := io.ReadFull(conn, st[:]); err != nil {
			_ = conn.Close()
			return nil, err
		}
		if st[1] != 0x00 {
			_ = conn.Close()
			return nil, errors.New("socks: username/password rejected by the server")
		}
	default:
		_ = conn.Close()
		return nil, fmt.Errorf("socks: unsupported method 0x%02x", sel[1])
	}

	req := []byte{0x05, 0x01, 0x00}
	reqBuf := bytes.NewBuffer(req)
	writeAddress(reqBuf, host, port)
	if _, err := conn.Write(reqBuf.Bytes()); err != nil {
		_ = conn.Close()
		return nil, err
	}
	var head [4]byte
	if _, err := io.ReadFull(conn, head[:]); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("socks CONNECT reply: %w", err)
	}
	if head[1] != 0x00 {
		_ = conn.Close()
		return nil, fmt.Errorf("socks CONNECT failed: %s", socksError(head[1]))
	}
	if err := skipAddress(conn, head[3]); err != nil {
		_ = conn.Close()
		return nil, err
	}
	_ = conn.SetDeadline(time.Time{})
	return conn, nil
}

// skipAddress consumes the BND.ADDR/BND.PORT of a reply.
func skipAddress(r io.Reader, atyp byte) error {
	switch atyp {
	case 0x01:
		var b [6]byte
		_, err := io.ReadFull(r, b[:])
		return err
	case 0x04:
		var b [18]byte
		_, err := io.ReadFull(r, b[:])
		return err
	case 0x03:
		var l [1]byte
		if _, err := io.ReadFull(r, l[:]); err != nil {
			return err
		}
		name := make([]byte, int(l[0])+2)
		_, err := io.ReadFull(r, name)
		return err
	}
	return nil
}

func socksError(code byte) string {
	switch code {
	case socksFailure:
		return "general SOCKS server failure"
	case socksNotAllowed:
		return "connection not allowed by ruleset"
	case socksNetworkUnreach:
		return "network unreachable"
	case socksHostUnreach:
		return "host unreachable"
	case socksRefused:
		return "connection refused"
	case socksTTLExpired:
		return "TTL expired"
	case socksCmdUnsupported:
		return "command not supported"
	case socksAddrTypeUnsupported:
		return "address type not supported"
	}
	return fmt.Sprintf("error 0x%02x", code)
}
