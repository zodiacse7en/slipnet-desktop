package engine

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"time"

	"github.com/zodiacse7en/slipnet-desktop/internal/proxy"
	"github.com/zodiacse7en/slipnet-desktop/internal/tunnel"
)

// probeTarget is one address the check tries.
type probeTarget struct {
	addr string
	dns  bool // the address speaks DNS, so a question can be asked over it
}

// probeTargets are the addresses the local path is asked to reach before the
// session is called connected. They are public DNS servers, so an exit that
// allows DNS - the whole point of a DNS tunnel - allows them. A couple of
// HTTPS ports are in the list too, for an exit that only forwards web
// traffic.
//
// The DNS ones are asked a real question, because a connection that opens
// says nothing about the traffic behind it.
var probeTargets = []probeTarget{
	{addr: "1.1.1.1:53", dns: true},
	{addr: "8.8.8.8:53", dns: true},
	{addr: "9.9.9.9:53", dns: true},
	{addr: "8.8.4.4:53", dns: true},
	{addr: "1.1.1.1:443"},
	{addr: "9.9.9.9:443"},
}

const (
	// verifyBudget is how long the check may take before it gives up. A DNS
	// tunnel needs a moment to bring its session up, and the first attempt
	// is often made before the session is ready.
	verifyBudget = 60 * time.Second
	// probeTimeout is how long a single target may take. The dial goes
	// through the tunnel, so it is slower than a local one.
	probeTimeout = 5 * time.Second
	// probePause is the wait between two rounds of targets.
	probePause = 3 * time.Second
)

// verifyTunnel asks the whole local path to carry one real exchange: the
// SOCKS5 listener the user points their applications at, the dial behind it
// and the tunnel exit. A path that cannot do that is not connected, whatever
// the tunnel library says about it.
//
// The check keeps trying for a while: a DNS tunnel needs a moment to bring
// its session up, and the first attempt is often made before the session is
// ready. It gives up after a minute rather than sitting there forever.
//
// This sends one DNS question to a public DNS server through the local
// proxy, which tells that server the address of the exit. Nothing else is
// sent, and the check can be turned off in the settings.
func verifyTunnel(ctx context.Context, socksAddr, socksUser, socksPass string, exit tunnel.Exit) error {
	deadline := time.Now().Add(verifyBudget)
	var last error
	for time.Now().Before(deadline) {
		for _, target := range probeTargets {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			err := probeLocal(ctx, socksAddr, socksUser, socksPass, target)
			if err == nil {
				return nil
			}
			last = err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(probePause):
		}
	}
	if last == nil {
		last = errors.New("no probe target could be reached")
	}
	// The exit is asked on its own as well, so the message can say which
	// half of the path is broken: the tunnel, or the local proxy in front
	// of it.
	if err := probeExit(ctx, exit); err == nil {
		return fmt.Errorf("the tunnel carries traffic but the local SOCKS5 path does not: %w", last)
	}
	return fmt.Errorf("the tunnel did not carry any traffic: %w", last)
}

// probeLocal asks the local proxy for one connection and, when the target
// speaks DNS, for one answer as well.
func probeLocal(ctx context.Context, socksAddr, user, pass string, target probeTarget) error {
	probeCtx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	conn, err := proxy.SocksDial(probeCtx, localAddr(socksAddr), user, pass, target.addr)
	if err != nil {
		return err
	}
	defer conn.Close()
	// SocksDial clears the deadline on the connection it returns, so the
	// answer is given one of its own here.
	_ = conn.SetDeadline(time.Now().Add(probeTimeout))
	if !target.dns {
		return nil
	}
	return askDNS(conn)
}

// localAddr returns an address the check can dial. A listener bound to every
// interface is reached through the loopback.
func localAddr(addr string) string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsUnspecified() {
		return net.JoinHostPort("127.0.0.1", port)
	}
	return addr
}

// probeExit asks the tunnel exit for a connection without the local proxy in
// between. It is only used to tell the two halves of a failure apart.
func probeExit(ctx context.Context, exit tunnel.Exit) error {
	probeCtx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	conn, err := exit.DialContext(probeCtx, "tcp", probeTargets[0].addr)
	if err != nil {
		return err
	}
	_ = conn.Close()
	return nil
}

// askDNS sends a real question and waits for the answer. The reply proves
// that the tunnel carries data in both directions and not only a handshake.
func askDNS(conn net.Conn) error {
	query := dnsQuery()
	frame := make([]byte, 0, len(query)+2)
	frame = binary.BigEndian.AppendUint16(frame, uint16(len(query)))
	frame = append(frame, query...)
	if _, err := conn.Write(frame); err != nil {
		return fmt.Errorf("send the DNS query: %w", err)
	}
	var head [2]byte
	if _, err := io.ReadFull(conn, head[:]); err != nil {
		return fmt.Errorf("read the DNS answer: %w", err)
	}
	size := int(binary.BigEndian.Uint16(head[:]))
	if size == 0 {
		return errors.New("the DNS server sent an empty answer")
	}
	answer := make([]byte, size)
	if _, err := io.ReadFull(conn, answer); err != nil {
		return fmt.Errorf("read the DNS answer: %w", err)
	}
	return nil
}

// dnsQuery builds an A record query for example.com.
func dnsQuery() []byte {
	return []byte{
		0x12, 0x34, // id
		0x01, 0x00, // flags: recursion desired
		0x00, 0x01, // one question
		0x00, 0x00, // no answers
		0x00, 0x00, // no authority records
		0x00, 0x00, // no additional records
		0x07, 'e', 'x', 'a', 'm', 'p', 'l', 'e',
		0x03, 'c', 'o', 'm',
		0x00,       // the name ends here
		0x00, 0x01, // type A
		0x00, 0x01, // class IN
	}
}
