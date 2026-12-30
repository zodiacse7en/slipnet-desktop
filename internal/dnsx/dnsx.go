// Package dnsx contains a small, allocation-light DNS message codec plus the
// transports the scanner and the DoH profile need (UDP, TCP, DoT, DoH) and a
// loopback DNS server that forwards to a DoH endpoint.
package dnsx

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net"
	"strings"
	"time"
)

// Record types used by SlipNet.
const (
	TypeA     uint16 = 1
	TypeNS    uint16 = 2
	TypeCNAME uint16 = 5
	TypeSOA   uint16 = 6
	TypePTR   uint16 = 12
	TypeMX    uint16 = 15
	TypeTXT   uint16 = 16
	TypeAAAA  uint16 = 28
	TypeSRV   uint16 = 33
	TypeCAA   uint16 = 257
	TypeNULL  uint16 = 10
	EdnsOpt   uint16 = 41
)

// TypeFromString maps a wire-format name (as used by VayDNS profiles) to a
// record type number.
func TypeFromString(s string) uint16 {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "a":
		return TypeA
	case "aaaa":
		return TypeAAAA
	case "cname":
		return TypeCNAME
	case "mx":
		return TypeMX
	case "ns":
		return TypeNS
	case "ptr":
		return TypePTR
	case "srv":
		return TypeSRV
	case "caa":
		return TypeCAA
	case "null":
		return TypeNULL
	default:
		return TypeTXT
	}
}

// StringFromType is the inverse of TypeFromString.
func StringFromType(t uint16) string {
	switch t {
	case TypeA:
		return "a"
	case TypeAAAA:
		return "aaaa"
	case TypeCNAME:
		return "cname"
	case TypeMX:
		return "mx"
	case TypeNS:
		return "ns"
	case TypePTR:
		return "ptr"
	case TypeSRV:
		return "srv"
	case TypeCAA:
		return "caa"
	case TypeNULL:
		return "null"
	default:
		return "txt"
	}
}

// RCODE values.
const (
	RCodeNoError  = 0
	RCodeFormErr  = 1
	RCodeServFail = 2
	RCodeNXDomain = 3
	RCodeRefused  = 5
)

// ErrMalformed is returned when a message cannot be parsed.
var ErrMalformed = errors.New("dns: malformed message")

// Question is a single query record.
type Question struct {
	Name  string
	Type  uint16
	Class uint16
}

// Record is a single answer (or additional) resource record.
type Record struct {
	Name  string
	Type  uint16
	Class uint16
	TTL   uint32
	Data  []byte
	Text  string
}

// Message is a parsed DNS message.
type Message struct {
	ID         uint16
	Response   bool
	Opcode     uint8
	Authoritative bool
	Truncated  bool
	RCode      uint8
	Questions  []Question
	Answers    []Record
	Others     []Record
	EDNS       bool
	EDNSUDPSize uint16
	Remaining  []byte
}

// BuildQuery encodes a query for name/type. When ednsUDPSize is non-zero an
// EDNS(0) OPT record is appended advertising that payload size.
func BuildQuery(name string, qtype uint16, ednsUDPSize int) []byte {
	buf := make([]byte, 12, 64)
	id := rand.Uint32() & 0xffff
	binary.BigEndian.PutUint16(buf[0:2], uint16(id))
	binary.BigEndian.PutUint16(buf[2:4], 0x0100) // recursion desired
	binary.BigEndian.PutUint16(buf[4:6], 1)      // one question
	if ednsUDPSize > 0 {
		binary.BigEndian.PutUint16(buf[10:12], 1) // one additional record
	}
	buf = appendName(buf, name)
	var tail [4]byte
	binary.BigEndian.PutUint16(tail[0:2], qtype)
	binary.BigEndian.PutUint16(tail[2:4], 1) // IN
	buf = append(buf, tail[:]...)

	if ednsUDPSize > 0 {
		// OPT as defined by RFC 6891: a one-octet root name, then TYPE, CLASS as
		// the requested UDP payload size, a four-octet TTL holding the extended
		// rcode, the version and the flags, then a zero RDLENGTH — eleven octets
		// in all. An earlier revision emitted the root name twice, which shifted
		// TYPE to 0 and made the record unreadable, so EDNS0 never applied.
		buf = append(buf, 0) // root name
		opt := make([]byte, 10)
		binary.BigEndian.PutUint16(opt[0:2], EdnsOpt)
		binary.BigEndian.PutUint16(opt[2:4], uint16(ednsUDPSize))
		binary.BigEndian.PutUint16(opt[4:6], 0) // extended rcode and version
		binary.BigEndian.PutUint16(opt[6:8], 0) // flags
		binary.BigEndian.PutUint16(opt[8:10], 0) // rdlength
		buf = append(buf, opt...)
	}
	return buf
}

func appendName(dst []byte, name string) []byte {
	name = strings.TrimSuffix(name, ".")
	for _, label := range strings.Split(name, ".") {
		if label == "" {
			continue
		}
		if len(label) > 63 {
			label = label[:63]
		}
		dst = append(dst, byte(len(label)))
		dst = append(dst, label...)
	}
	return append(dst, 0)
}

// Parse decodes a DNS message. Trailing garbage stops parsing without an
// error, because censored networks sometimes append or truncate records.
func Parse(msg []byte) (*Message, error) {
	if len(msg) < 12 {
		return nil, ErrMalformed
	}
	m := &Message{}
	m.ID = binary.BigEndian.Uint16(msg[0:2])
	flags := binary.BigEndian.Uint16(msg[2:4])
	m.Response = flags&0x8000 != 0
	m.Opcode = uint8(flags >> 11 & 0xf)
	m.Authoritative = flags&0x0400 != 0
	m.Truncated = flags&0x0200 != 0
	m.RCode = uint8(flags & 0x0f)
	qd := int(binary.BigEndian.Uint16(msg[4:6]))
	an := int(binary.BigEndian.Uint16(msg[6:8]))
	ns := int(binary.BigEndian.Uint16(msg[8:10]))
	ar := int(binary.BigEndian.Uint16(msg[10:12]))

	pos := 12
	for i := 0; i < qd; i++ {
		name, next, err := readName(msg, pos)
		if err != nil {
			return m, nil
		}
		if next+4 > len(msg) {
			return m, nil
		}
		m.Questions = append(m.Questions, Question{
			Name:  name,
			Type:  binary.BigEndian.Uint16(msg[next : next+2]),
			Class: binary.BigEndian.Uint16(msg[next+2 : next+4]),
		})
		pos = next + 4
	}
	readRRs := func(n int) []Record {
		var out []Record
		for i := 0; i < n; i++ {
			name, next, err := readName(msg, pos)
			if err != nil {
				return out
			}
			if next+10 > len(msg) {
				return out
			}
			rt := binary.BigEndian.Uint16(msg[next : next+2])
			class := binary.BigEndian.Uint16(msg[next+2 : next+4])
			ttl := binary.BigEndian.Uint32(msg[next+4 : next+8])
			rdl := int(binary.BigEndian.Uint16(msg[next+8 : next+10]))
			start := next + 10
			end := start + rdl
			if end > len(msg) {
				return out
			}
			data := msg[start:end]
			rec := Record{Name: name, Type: rt, Class: class, TTL: ttl, Data: append([]byte(nil), data...)}
			if rt == EdnsOpt {
				m.EDNS = true
				m.EDNSUDPSize = class // the request payload size field
			} else {
				rec.Text = renderRData(msg, start, rt, data)
			}
			out = append(out, rec)
			pos = end
		}
		return out
	}
	m.Answers = readRRs(an)
	m.Others = append(readRRs(ns), readRRs(ar)...)
	if pos < len(msg) {
		m.Remaining = append([]byte(nil), msg[pos:]...)
	}
	return m, nil
}

func renderRData(msg []byte, rdataOff int, rtype uint16, data []byte) string {
	switch rtype {
	case TypeA:
		if len(data) == 4 {
			return net.IP(data).String()
		}
	case TypeAAAA:
		if len(data) == 16 {
			return net.IP(data).String()
		}
	case TypeTXT:
		var parts []string
		for i := 0; i < len(data); {
			l := int(data[i])
			i++
			if i+l > len(data) {
				l = len(data) - i
			}
			parts = append(parts, string(data[i:i+l]))
			i += l
		}
		return strings.Join(parts, "")
	case TypeCNAME, TypeNS, TypePTR:
		if name, _, err := readName(msg, rdataOff); err == nil && name != "" {
			return name
		}
	}
	return fmt.Sprintf("%d bytes", len(data))
}

// readName decodes an uncompressed or compressed domain name.
func readName(msg []byte, pos int) (string, int, error) {
	var b strings.Builder
	jumps := 0
	consumed := pos
	first := true
	for {
		if pos >= len(msg) {
			return "", 0, ErrMalformed
		}
		l := int(msg[pos])
		if l == 0 {
			pos++
			if first {
				consumed = pos
			}
			break
		}
		if l&0xc0 == 0xc0 {
			if pos+1 >= len(msg) {
				return "", 0, ErrMalformed
			}
			ptr := int(binary.BigEndian.Uint16(msg[pos:pos+2]) & 0x3fff)
			if first {
				consumed = pos + 2
			}
			jumps++
			if jumps > 8 || ptr >= len(msg) {
				return "", 0, ErrMalformed
			}
			pos = ptr
			first = false
			continue
		}
		if l > 63 || pos+1+l > len(msg) {
			return "", 0, ErrMalformed
		}
		if !first || b.Len() > 0 {
			b.WriteByte('.')
		}
		b.Write(msg[pos+1 : pos+1+l])
		pos += 1 + l
		if first {
			consumed = pos
		}
	}
	return b.String(), consumed, nil
}

// HasAnswer reports whether the message carries at least one usable answer.
func (m *Message) HasAnswer() bool { return len(m.Answers) > 0 }

// Server talks to one recursive resolver over a chosen transport.
type Server struct {
	Addr        string // host:port, defaults to :53
	Transport   string // udp | tcp | dot | doh
	DoHURL      string
	ServerName  string // TLS server name override for dot/doh
	InsecureTLS bool
	Timeout     time.Duration
	Proxy       string // optional socks5//http URL for the bootstrap dial
}

// Query sends msg and returns the raw response.
func (s *Server) Query(ctx context.Context, msg []byte) ([]byte, error) {
	timeout := s.Timeout
	if timeout == 0 {
		timeout = 5 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	switch strings.ToLower(s.Transport) {
	case "doh":
		return s.queryDoH(ctx, msg)
	case "dot":
		return s.queryTLS(ctx, msg)
	case "tcp":
		return s.queryTCP(ctx, msg)
	default:
		return s.queryUDP(ctx, msg)
	}
}

func (s *Server) addrOr(def string) string {
	if s.Addr == "" {
		return def
	}
	if _, _, err := net.SplitHostPort(s.Addr); err != nil {
		return net.JoinHostPort(s.Addr, "53")
	}
	return s.Addr
}

func (s *Server) queryUDP(ctx context.Context, msg []byte) ([]byte, error) {
	d := net.Dialer{Timeout: s.Timeout}
	conn, err := d.DialContext(ctx, "udp", s.addrOr("8.8.8.8:53"))
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	if _, err := conn.Write(msg); err != nil {
		return nil, err
	}
	buf := make([]byte, 65535)
	n, err := conn.Read(buf)
	if err != nil {
		return nil, err
	}
	return buf[:n], nil
}

func (s *Server) queryTCP(ctx context.Context, msg []byte) ([]byte, error) {
	d := net.Dialer{Timeout: s.Timeout}
	conn, err := d.DialContext(ctx, "tcp", s.addrOr("8.8.8.8:53"))
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	var head [2]byte
	binary.BigEndian.PutUint16(head[:], uint16(len(msg)))
	if _, err := conn.Write(append(head[:], msg...)); err != nil {
		return nil, err
	}
	if _, err := io.ReadFull(conn, head[:]); err != nil {
		return nil, err
	}
	out := make([]byte, binary.BigEndian.Uint16(head[:]))
	if _, err := io.ReadFull(conn, out); err != nil {
		return nil, err
	}
	return out, nil
}

// Name serves a random sub-domain of domain, the way the tunnel obfuscates
// payloads. It is used by the scanner's hijack and NXDOMAIN probes.
func Name(domain string) string {
	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789"
	var b bytes.Buffer
	for i := 0; i < 12; i++ {
		b.WriteByte(alphabet[rand.Intn(len(alphabet))])
	}
	domain = strings.Trim(domain, ".")
	return b.String() + "." + domain
}
