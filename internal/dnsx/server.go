package dnsx

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"
)

// LocalServer is a loopback stub resolver: applications point their system DNS
// at it and every query is forwarded to the upstream Server (typically DoH).
// It is what the "DNS over HTTPS" profile type exposes on desktop.
type LocalServer struct {
	Upstream *Server
	UDPAddr  *net.UDPAddr
	TCPAddr  *net.TCPAddr

	udpConn *net.UDPConn
	tcpLn   net.Listener

	mu       sync.Mutex
	sessions map[uint16]chan []byte
	closeOnce sync.Once
	done     chan struct{}
	wg       sync.WaitGroup
}

// Listen binds both UDP and TCP on the given address (e.g. 127.0.0.1:15353).
func (l *LocalServer) Listen(addr string) error {
	udpAddr, err := net.ResolveUDPAddr("udp", addr)
	if err != nil {
		return err
	}
	tcpAddr, err := net.ResolveTCPAddr("tcp", addr)
	if err != nil {
		return err
	}
	udp, err := net.ListenUDP("udp", udpAddr)
	if err != nil {
		return err
	}
	tcp, err := net.ListenTCP("tcp", tcpAddr)
	if err != nil {
		_ = udp.Close()
		return err
	}
	l.UDPAddr = udp.LocalAddr().(*net.UDPAddr)
	l.TCPAddr = tcp.LocalAddr().(*net.TCPAddr)
	l.udpConn = udp
	l.tcpLn = tcp
	l.sessions = map[uint16]chan []byte{}
	l.done = make(chan struct{})

	l.wg.Add(2)
	go l.serveUDP()
	go l.serveTCP()
	return nil
}

// Addr is the address the server listens on once Start succeeds.
func (l *LocalServer) Addr() string {
	if l.UDPAddr == nil {
		return ""
	}
	return l.UDPAddr.String()
}

// Close stops both listeners.
func (l *LocalServer) Close() error {
	l.closeOnce.Do(func() {
		if l.done == nil {
			return
		}
		close(l.done)
		if l.udpConn != nil {
			_ = l.udpConn.Close()
		}
		if l.tcpLn != nil {
			_ = l.tcpLn.Close()
		}
	})
	l.wg.Wait()
	return nil
}

func (l *LocalServer) serveUDP() {
	defer l.wg.Done()
	buf := make([]byte, 65535)
	for {
		select {
		case <-l.done:
			return
		default:
		}
		n, peer, err := l.udpConn.ReadFromUDP(buf)
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			continue
		}
		msg := make([]byte, n)
		copy(msg, buf[:n])
		l.wg.Add(1)
		go func() {
			defer l.wg.Done()
			l.handleUDP(msg, peer)
		}()
	}
}

func (l *LocalServer) handleUDP(msg []byte, peer *net.UDPAddr) {
	resp, err := l.forward(msg)
	if err != nil {
		resp = serveFailure(msg)
	}
	deadline := time.Now().Add(5 * time.Second)
	_ = l.udpConn.SetWriteDeadline(deadline)
	_, _ = l.udpConn.WriteToUDP(resp, peer)
}

func (l *LocalServer) serveTCP() {
	defer l.wg.Done()
	for {
		conn, err := l.tcpLn.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			continue
		}
		l.wg.Add(1)
		go func() {
			defer l.wg.Done()
			defer conn.Close()
			_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
			var head [2]byte
			if _, err := io.ReadFull(conn, head[:]); err != nil {
				return
			}
			msg := make([]byte, binary.BigEndian.Uint16(head[:]))
			if len(msg) == 0 || len(msg) > 65535 {
				return
			}
			if _, err := io.ReadFull(conn, msg); err != nil {
				return
			}
			resp, err := l.forward(msg)
			if err != nil {
				resp = serveFailure(msg)
			}
			binary.BigEndian.PutUint16(head[:], uint16(len(resp)))
			_, _ = conn.Write(append(head[:], resp...))
		}()
	}
}

func (l *LocalServer) forward(msg []byte) ([]byte, error) {
	if len(msg) < 12 {
		return nil, ErrMalformed
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	resp, err := l.Upstream.Query(ctx, msg)
	if err != nil {
		return nil, err
	}
	// Rewrite the identifier so a client that raced two queries cannot mix up
	// the answers, and clear the TC bit when the reply fits in 512 bytes:
	// leaving TC set would make the client retry over TCP forever.
	if len(resp) >= 2 {
		binary.BigEndian.PutUint16(resp[0:2], binary.BigEndian.Uint16(msg[0:2]))
	}
	parsed, perr := Parse(resp)
	if perr == nil && parsed.Truncated && len(resp) <= 512 {
		resp[2] &^= 0x02
	}
	return resp, nil
}

// serveFailure builds a SERVFAIL reply for the question in msg.
func serveFailure(msg []byte) []byte {
	if len(msg) < 12 {
		return nil
	}
	end := 12
	for end < len(msg) && msg[end-1] != 0 && msg[end]&0xc0 != 0xc0 {
		end += 1 + int(msg[end])
	}
	if end+4 > len(msg) {
		end = len(msg)
	} else {
		end += 4
	}
	out := make([]byte, 12)
	copy(out[0:2], msg[0:2])
	binary.BigEndian.PutUint16(out[2:4], 0x8185) // response, RD, RA, SERVFAIL
	binary.BigEndian.PutUint16(out[4:6], 1)
	return append(out, msg[12:end]...)
}

// ProbeResolver sends a root NS query and reports reachability plus latency.
// It is the cheapest "is this resolver alive" check the scanner starts with.
func ProbeResolver(ctx context.Context, s *Server) (time.Duration, error) {
	start := time.Now()
	msg := BuildQuery("www.google.com.", TypeA, 1232)
	resp, err := s.Query(ctx, msg)
	if err != nil {
		return 0, err
	}
	if _, err := Parse(resp); err != nil {
		return time.Since(start), fmt.Errorf("unparsable reply: %w", err)
	}
	return time.Since(start), nil
}
