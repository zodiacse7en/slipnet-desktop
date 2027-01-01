package proxy

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// handleHTTP serves CONNECT (tunnelled TCP, used for HTTPS) and absolute-URI
// requests, so pointing a browser at "http://127.0.0.1:port" also works.
func (s *Server) handleHTTP(client net.Conn) {
	defer client.Close()
	_ = client.SetReadDeadline(time.Now().Add(30 * time.Second))

	br := bufio.NewReader(client)
	req, err := http.ReadRequest(br)
	if err != nil {
		writeHTTPStatus(client, http.StatusBadRequest, "malformed request")
		return
	}
	if strings.EqualFold(req.Method, "CONNECT") {
		s.httpConnect(client, br, req)
		return
	}
	s.httpForward(client, br, req)
}

func (s *Server) httpConnect(client net.Conn, br *bufio.Reader, req *http.Request) {
	host, portStr, err := net.SplitHostPort(req.Host)
	if err != nil {
		host = req.Host
		portStr = "443"
	}
	port, _ := strconv.Atoi(portStr)
	target := net.JoinHostPort(host, strconv.Itoa(port))

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	up, err := s.Dial(ctx, "tcp", target)
	if err != nil {
		s.report("tcp", target, err)
		writeHTTPStatus(client, http.StatusBadGateway, err.Error())
		return
	}
	// The upstream belongs to this relay: it is closed when the relay ends and
	// when the server shuts down, so a shutdown is not held up by a read that
	// never comes back.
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
	s.report("tcp", target, nil)
	s.beginConn()
	defer s.endConn()

	if _, err := client.Write([]byte("HTTP/1.1 200 Connection established\r\nProxy-Agent: SlipNet\r\n\r\n")); err != nil {
		return
	}
	// Bytes the bufio reader already pulled past the request headers belong to
	// the tunnel and must be handed to the upstream before the raw relay.
	if n := br.Buffered(); n > 0 {
		extra := make([]byte, n)
		if _, err := io.ReadFull(br, extra); err == nil {
			if _, err := up.Write(extra); err != nil {
				return
			}
		}
	}
	setDeadlines(client, up)
	relay(client, up, &s.Counters.Up, &s.Counters.Down)
}

// httpForward rewrites the request to origin-form, hands it to the upstream,
// then pipes both directions without re-framing the HTTP layer.
func (s *Server) httpForward(client net.Conn, br *bufio.Reader, req *http.Request) {
	targetURL := req.URL
	if targetURL == nil || targetURL.Host == "" {
		writeHTTPStatus(client, http.StatusBadRequest, "expected an absolute URL")
		return
	}
	host := targetURL.Hostname()
	port := targetURL.Port()
	if port == "" {
		if targetURL.Scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	target := net.JoinHostPort(host, port)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	up, err := s.Dial(ctx, "tcp", target)
	if err != nil {
		s.report("tcp", target, err)
		writeHTTPStatus(client, http.StatusBadGateway, err.Error())
		return
	}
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
	s.report("tcp", target, nil)
	s.beginConn()
	defer s.endConn()

	req.URL.Scheme = ""
	req.URL.Host = ""
	req.RequestURI = req.URL.RequestURI()
	req.Proto, req.ProtoMajor, req.ProtoMinor = "HTTP/1.1", 1, 1
	if req.Header == nil {
		req.Header = make(http.Header)
	}
	req.Header.Set("Proxy-Connection", "keep-alive")

	w := &countingWriter{w: up, n: &s.Counters.Up}
	if err := req.Write(w); err != nil {
		writeHTTPStatus(client, http.StatusBadGateway, err.Error())
		return
	}
	go func() {
		_, _ = io.Copy(w, br)
		closeWrite(up)
	}()
	setDeadlines(client, up)
	relay(client, up, &s.Counters.Up, &s.Counters.Down)
}

func (s *Server) beginConn() {
	s.Counters.Active.Add(1)
	s.Counters.Total.Add(1)
}

func (s *Server) endConn() { s.Counters.Active.Add(-1) }

type countingWriter struct {
	w io.Writer
	n *atomic.Int64
}

func (c countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	if c.n != nil {
		c.n.Add(int64(n))
	}
	return n, err
}

func writeHTTPStatus(c net.Conn, code int, msg string) {
	body := "SlipNet: " + msg + "\n"
	resp := "HTTP/1.1 " + strconv.Itoa(code) + " " + http.StatusText(code) +
		"\r\nContent-Type: text/plain\r\nContent-Length: " + strconv.Itoa(len(body)) +
		"\r\nConnection: close\r\n\r\n" + body
	_, _ = c.Write([]byte(resp))
}
