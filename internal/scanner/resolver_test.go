package scanner

import (
	"testing"
)

// TestResolverAddrUnderstandsEveryShape is the fix for the scan that came
// back empty: the resolver list carries "8.8.8.8:53:0" when it comes from a
// profile, and the dialer used to be handed "8.8.8.8:53:0:53", which is not
// an address at all.
func TestResolverAddrUnderstandsEveryShape(t *testing.T) {
	cases := []struct {
		in   string
		def  string
		want string
	}{
		{"8.8.8.8", "53", "8.8.8.8:53"},
		{"8.8.8.8:53", "53", "8.8.8.8:53"},
		{"8.8.8.8:53:0", "53", "8.8.8.8:53"},
		{"8.8.8.8:53:1", "53", "8.8.8.8:53"},
		{"8.8.8.8:5353", "53", "8.8.8.8:5353"},
		{"8.8.8.8", "853", "8.8.8.8:853"},
		{"8.8.8.8:53", "853", "8.8.8.8:53"},
		{"[2001:4860:4860::8888]", "53", "[2001:4860:4860::8888]:53"},
		{"[2001:4860:4860::8888]:53", "53", "[2001:4860:4860::8888]:53"},
		{"2001:4860:4860::8888", "53", "[2001:4860:4860::8888]:53"},
		{"  1.1.1.1  ", "53", "1.1.1.1:53"},
		{"dns.example.com", "53", "dns.example.com:53"},
	}
	for _, c := range cases {
		if got := resolverAddr(c.in, c.def); got != c.want {
			t.Errorf("resolverAddr(%q, %q) = %q, want %q", c.in, c.def, got, c.want)
		}
	}
}

// TestServerForUsesTheTransportDefault covers the DNS over TLS case, where
// the port is 853 unless the entry names one.
func TestServerForUsesTheTransportDefault(t *testing.T) {
	s := New(Options{Transport: "dot"}, nil)
	if got := s.serverFor("8.8.8.8", "dot").Addr; got != "8.8.8.8:853" {
		t.Errorf("dot address = %q", got)
	}
	if got := s.serverFor("8.8.8.8:5353", "dot").Addr; got != "8.8.8.8:5353" {
		t.Errorf("an explicit port must win: %q", got)
	}
	u := New(Options{Transport: "udp"}, nil)
	if got := u.serverFor("8.8.8.8:53:0", "udp").Addr; got != "8.8.8.8:53" {
		t.Errorf("the wire form must not reach the dialer: %q", got)
	}
}

// TestNormalizeResolverAcceptsTheWireForm covers the end-to-end test, which
// took the same broken address and failed on every resolver.
func TestNormalizeResolverAcceptsTheWireForm(t *testing.T) {
	cases := map[string]string{
		"8.8.8.8":            "8.8.8.8:53",
		"8.8.8.8:53:0":       "8.8.8.8:53",
		"8.8.8.8:53:1":       "8.8.8.8:53",
		"8.8.8.8:5353":       "8.8.8.8:5353",
		"[2001:4860::8888]":  "[2001:4860::8888]:53",
		"2001:4860::8888":    "[2001:4860::8888]:53",
	}
	for in, want := range cases {
		if got := normalizeResolver(in); got != want {
			t.Errorf("normalizeResolver(%q) = %q, want %q", in, got, want)
		}
	}
}
