// Package statconn wraps a net.Conn and counts the bytes that pass through it.
package statconn

import (
	"net"
	"sync/atomic"
)

// Conn is a net.Conn that reports traffic to shared counters.
type Conn struct {
	net.Conn
	Up   *atomic.Int64
	Down *atomic.Int64
}

// Wrap returns c instrumented with the given counters (either may be nil).
func Wrap(c net.Conn, up, down *atomic.Int64) net.Conn {
	if c == nil {
		return nil
	}
	return &Conn{Conn: c, Up: up, Down: down}
}

// Read counts inbound bytes.
func (c *Conn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if n > 0 && c.Down != nil {
		c.Down.Add(int64(n))
	}
	return n, err
}

// Write counts outbound bytes.
func (c *Conn) Write(b []byte) (int, error) {
	n, err := c.Conn.Write(b)
	if n > 0 && c.Up != nil {
		c.Up.Add(int64(n))
	}
	return n, err
}

// Underlying returns the wrapped connection.
func (c *Conn) Underlying() net.Conn { return c.Conn }

var _ net.Conn = (*Conn)(nil)
