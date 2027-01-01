// Package proxy implements the local listener side of the desktop engine: a
// SOCKS5 server (RFC 1928/1929), an HTTP CONNECT proxy, and the SOCKS5 client
// used to reach the internal tunnel endpoints.
package proxy

import (
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

// Dialer resolves and opens a connection through the tunnel.
type Dialer func(ctx context.Context, network, addr string) (net.Conn, error)

// ErrUnsupported is returned for commands the server cannot serve.
var ErrUnsupported = errors.New("proxy: operation not supported")

// Counters accumulate traffic for the status screen and the throughput graph.
type Counters struct {
	Up        atomic.Int64
	Down      atomic.Int64
	Active    atomic.Int64
	Total     atomic.Int64
	Failures  atomic.Int64
	LastError atomic.Value // string
}

// Snapshot is an immutable read of the counters.
type Snapshot struct {
	Up, Down  int64
	Active    int64
	Total     int64
	Failures  int64
	LastError string
}

// Load copies the current values.
func (c *Counters) Load() Snapshot {
	s := Snapshot{
		Up:       c.Up.Load(),
		Down:     c.Down.Load(),
		Active:   c.Active.Load(),
		Total:    c.Total.Load(),
		Failures: c.Failures.Load(),
	}
	if v, ok := c.LastError.Load().(string); ok {
		s.LastError = v
	}
	return s
}

// Reset zeroes the counters (new session).
func (c *Counters) Reset() {
	c.Up.Store(0)
	c.Down.Store(0)
	c.Active.Store(0)
	c.Total.Store(0)
	c.Failures.Store(0)
	c.LastError.Store("")
}

// tally wraps a relay direction and adds byte counts to the counters.
func tally(dst io.Writer, src io.Reader, counter *atomic.Int64) (int64, error) {
	var written int64
	buf := make([]byte, 32*1024)
	for {
		n, rerr := src.Read(buf)
		if n > 0 {
			counter.Add(int64(n))
			w, werr := dst.Write(buf[:n])
			written += int64(w)
			if werr != nil {
				return written, werr
			}
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				return written, nil
			}
			return written, rerr
		}
	}
}

// relay copies in both directions, closing writes when a side finishes.
func relay(a, b net.Conn, up, down *atomic.Int64) {
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = tally(b, a, up)
		closeWrite(a)
	}()
	go func() {
		defer wg.Done()
		_, _ = tally(a, b, down)
		closeWrite(b)
	}()
	wg.Wait()
}

// closeWrite half-closes a TCP connection so the peer sees EOF.
func closeWrite(c net.Conn) {
	if tc, ok := c.(*net.TCPConn); ok {
		_ = tc.CloseWrite()
		return
	}
	if cw, ok := c.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
	}
}

// Server is one listening proxy endpoint.
type Server struct {
	Kind      string // "socks5" or "http"
	Addr      string
	Dial      Dialer
	Counters  *Counters
	User      string
	Pass      string
	AllowUDP  bool
	OnConnect func(network, target string, err error)

	ln      net.Listener
	closed  chan struct{}
	once    sync.Once
	wg      sync.WaitGroup

	// live holds the connections that are still open. They are closed when the
	// server shuts down, because a client that keeps a socket open would
	// otherwise hold the shutdown up until its idle deadline - five minutes -
	// and the window would freeze for exactly that long.
	liveMu sync.Mutex
	live   map[net.Conn]struct{}
}

// Listen binds the socket. A zero port is resolved to whatever the OS gives.
func (s *Server) Listen() error {
	if s.Counters == nil {
		s.Counters = &Counters{}
	}
	ln, err := net.Listen("tcp", s.Addr)
	if err != nil {
		return err
	}
	s.ln = ln
	s.closed = make(chan struct{})
	s.live = map[net.Conn]struct{}{}
	s.wg.Add(1)
	go s.acceptLoop()
	return nil
}

// track remembers a connection so that Close can end it.
func (s *Server) track(c net.Conn) {
	s.liveMu.Lock()
	if s.live == nil {
		s.live = map[net.Conn]struct{}{}
	}
	s.live[c] = struct{}{}
	s.liveMu.Unlock()
}

// untrack forgets a connection that has ended.
func (s *Server) untrack(c net.Conn) {
	s.liveMu.Lock()
	delete(s.live, c)
	s.liveMu.Unlock()
}

// closeLive ends the connections that are still open. The handlers are
// waiting on them, so this is what lets the shutdown finish at once.
func (s *Server) closeLive() {
	s.liveMu.Lock()
	conns := make([]net.Conn, 0, len(s.live))
	for c := range s.live {
		conns = append(conns, c)
	}
	s.liveMu.Unlock()
	for _, c := range conns {
		_ = c.Close()
	}
}

// Addr returns the bound address, useful when port 0 was requested.
func (s *Server) BoundAddr() string {
	if s.ln == nil {
		return s.Addr
	}
	return s.ln.Addr().String()
}

// Close stops accepting and returns once the loop has exited.
//
// The open connections are ended as well: a client that keeps its socket open
// would otherwise keep a handler - and this call - waiting for the idle
// deadline, which is what made disconnecting freeze the window.
func (s *Server) Close() error {
	s.once.Do(func() {
		if s.ln != nil {
			_ = s.ln.Close()
		}
		close(s.closed)
		s.closeLive()
	})
	s.wg.Wait()
	return nil
}

func (s *Server) acceptLoop() {
	defer s.wg.Done()
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			select {
			case <-s.closed:
				return
			default:
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				continue
			}
			return
		}
		s.track(conn)
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			defer s.untrack(conn)
			defer conn.Close()
			switch s.Kind {
			case "http":
				s.handleHTTP(conn)
			default:
				s.handleSOCKS5(conn)
			}
		}()
	}
}

// report notifies the observer hook without ever panicking on a nil callback.
func (s *Server) report(network, target string, err error) {
	if s.OnConnect == nil {
		return
	}
	s.OnConnect(network, target, err)
	if err != nil && s.Counters != nil {
		s.Counters.Failures.Add(1)
		s.Counters.LastError.Store(err.Error())
	}
}

// idleDeadline keeps half-open client sockets from pinning a goroutine.
const idleDeadline = 5 * time.Minute

func setDeadlines(conns ...net.Conn) {
	deadline := time.Now().Add(idleDeadline)
	for _, c := range conns {
		_ = c.SetDeadline(deadline)
	}
}
