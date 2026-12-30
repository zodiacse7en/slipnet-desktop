package dnsx

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func TestBuildQueryParsesBack(t *testing.T) {
	msg := BuildQuery("t.example.org", TypeTXT, 1232)
	m, err := Parse(msg)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if m.Response {
		t.Error("a query must not carry the QR bit")
	}
	if m.Opcode != 0 {
		t.Errorf("opcode = %d, want a standard query", m.Opcode)
	}
	if len(m.Questions) != 1 {
		t.Fatalf("%d questions, want 1", len(m.Questions))
	}
	q := m.Questions[0]
	if got := strings.TrimSuffix(q.Name, "."); got != "t.example.org" {
		t.Errorf("question name = %q", q.Name)
	}
	if q.Type != TypeTXT {
		t.Errorf("question type = %d, want TXT", q.Type)
	}
	if q.Class != 1 {
		t.Errorf("question class = %d, want IN", q.Class)
	}
	if !m.EDNS || m.EDNSUDPSize != 1232 {
		t.Errorf("EDNS(0): present=%v payload=%d, want 1232", m.EDNS, m.EDNSUDPSize)
	}
	if m.RCode != 0 {
		t.Errorf("rcode = %d", m.RCode)
	}
}

func TestBuildQueryWithoutEDNS(t *testing.T) {
	m, err := Parse(BuildQuery("example.org", TypeA, 0))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if m.EDNS {
		t.Error("no OPT record was requested")
	}
	if len(m.Answers)+len(m.Others) != 0 {
		t.Error("a query carries no records")
	}
}

func TestParseRejectsShortMessages(t *testing.T) {
	if _, err := Parse([]byte{0x12, 0x34}); err == nil {
		t.Error("a 2-byte message is not a DNS message")
	}
	if _, err := Parse(nil); err == nil {
		t.Error("nil is not a DNS message")
	}
}

func TestTypeMapping(t *testing.T) {
	cases := map[string]uint16{
		"a":     TypeA,
		"AAAA":  TypeAAAA,
		"txt":   TypeTXT,
		"cname": TypeCNAME,
		"mx":    TypeMX,
		"ns":    TypeNS,
		"srv":   TypeSRV,
		"caa":   TypeCAA,
		"null":  TypeNULL,
		"":      TypeTXT, // anything unknown falls back to TXT
	}
	for in, want := range cases {
		if got := TypeFromString(in); got != want {
			t.Errorf("TypeFromString(%q) = %d, want %d", in, got, want)
		}
	}
	if got := StringFromType(TypeFromString("srv")); got != "srv" {
		t.Errorf("round trip through the wire names gave %q", got)
	}
}

func TestNameIsSubdomainOfTunnel(t *testing.T) {
	// Name() prepends a random label; the tunnel relies on that staying inside
	// the authoritative zone, so the suffix must be the profile domain.
	for _, domain := range []string{"t.example.org", "example.com", "x.") {
		got := Name(domain)
		want := strings.Trim(domain, ".")
		if !strings.HasSuffix(got, "."+want) {
			t.Errorf("Name(%q) = %q, want a %q suffix", domain, got, want)
		}
		if label := got[:len(got)-len(want)-1]; len(label) != 12 {
			t.Errorf("Name(%q) generated a %d-byte label, want 12", domain, len(label))
		}
	}
}

// TestQueryOverTCP runs the real client path against an in-process resolver:
// the 2-byte length prefix, the request and the parsed answer all have to line
// up, and none of it needs the network.
func TestQueryOverTCP(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		var head [2]byte
		if _, err := io.ReadFull(conn, head[:]); err != nil {
			return
		}
		query := make([]byte, binary.BigEndian.Uint16(head[:]))
		if _, err := io.ReadFull(conn, query); err != nil {
			return
		}
		resp, err := cannedAnswer(query, "203.0.113.7")
		if err != nil {
			return
		}
		binary.BigEndian.PutUint16(head[:], uint16(len(resp)))
		_, _ = conn.Write(append(head[:], resp...))
	}()

	srv := &Server{Addr: ln.Addr().String(), Transport: "tcp", Timeout: 5 * time.Second}
	raw, err := srv.Query(context.Background(), BuildQuery("t.example.org", TypeA, 0))
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	m, err := Parse(raw)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if !m.Response {
		t.Error("the reply is not marked as a response")
	}
	if m.RCode != 0 {
		t.Errorf("rcode = %d", m.RCode)
	}
	if !m.HasAnswer() {
		t.Fatalf("no answers in %+v", m)
	}
	if got := m.Answers[0].Text; got != "203.0.113.7" {
		t.Errorf("answer = %q, want 203.0.113.7", got)
	}
	if m.Answers[0].Type != TypeA {
		t.Errorf("answer type = %d", m.Answers[0].Type)
	}
}

// TestQueryTCPEchoesTheRequestID guards against a mismatch between the query and
// the reply, which would make every answer look stale.
func TestQueryTCPEchoesTheRequestID(t *testing.T) {
	q := BuildQuery("t.example.org", TypeA, 0)
	resp, err := cannedAnswer(q, "198.51.100.1")
	if err != nil {
		t.Fatalf("cannedAnswer: %v", err)
	}
	m, err := Parse(resp)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if m.ID != binary.BigEndian.Uint16(q[0:2]) {
		t.Errorf("id = %d, want %d", m.ID, binary.BigEndian.Uint16(q[0:2]))
	}
	if len(m.Questions) != 1 || strings.TrimSuffix(m.Questions[0].Name, ".") != "t.example.org" {
		t.Errorf("question section was not echoed: %+v", m.Questions)
	}
}

// cannedAnswer turns a query into a one-A-record response.
func cannedAnswer(query []byte, ip string) ([]byte, error) {
	if len(query) < 12 {
		return nil, io.ErrShortBuffer
	}
	out := make([]byte, 12)
	copy(out, query[:12])
	binary.BigEndian.PutUint16(out[2:4], 0x8180) // response, RA, no error
	binary.BigEndian.PutUint16(out[6:8], 1)      // one answer
	out = append(out, query[12:]...)             // question section, verbatim

	recIP := net.ParseIP(ip).To4()
	if recIP == nil {
		return nil, io.ErrUnexpectedEOF
	}
	out = append(out, 0xC0, 0x0C) // name pointer back to offset 12
	var rr [10]byte
	binary.BigEndian.PutUint16(rr[0:2], TypeA)
	binary.BigEndian.PutUint16(rr[2:4], 1) // IN
	binary.BigEndian.PutUint32(rr[4:8], 60)
	binary.BigEndian.PutUint16(rr[8:10], 4)
	out = append(out, rr[:]...)
	out = append(out, recIP...)
	return out, nil
}
