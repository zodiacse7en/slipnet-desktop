package model

import (
	"strings"
	"testing"
)

// TestResolverDisplayDropsTheEmptyTail is the fix for the ":53:0" the user
// kept finding in the saved resolvers: the default port and the
// authoritative flag say nothing, so the box shows neither.
func TestResolverDisplayDropsTheEmptyTail(t *testing.T) {
	cases := []struct {
		in   Resolver
		want string
	}{
		{Resolver{Host: "8.8.8.8", Port: 53}, "8.8.8.8"},
		{Resolver{Host: "8.8.8.8"}, "8.8.8.8"},
		{Resolver{Host: "8.8.8.8", Port: 5353}, "8.8.8.8:5353"},
		{Resolver{Host: "8.8.8.8", Port: 53, Authoritative: true}, "8.8.8.8:53:1"},
		{Resolver{Host: "2001:4860:4860::8888", Port: 53}, "[2001:4860:4860::8888]"},
		{Resolver{Host: "  "}, ""},
	}
	for _, c := range cases {
		if got := c.in.Display(); got != c.want {
			t.Errorf("Display(%+v) = %q, want %q", c.in, got, c.want)
		}
	}
}

// TestResolverDisplaySurvivesARoundTrip is what the interface does: the
// resolver is shown, read back and shown again. The result must not drift.
func TestResolverDisplaySurvivesARoundTrip(t *testing.T) {
	in := []Resolver{
		{Host: "8.8.8.8", Port: 53},
		{Host: "1.1.1.1", Port: 5353},
		{Host: "2001:4860:4860::8888", Port: 53},
	}
	back := ParseResolverList(DisplayResolvers(in))
	if len(back) != len(in) {
		t.Fatalf("round trip lost entries: %d -> %d", len(in), len(back))
	}
	for i := range in {
		if back[i].Host != in[i].Host || back[i].Port != in[i].Port {
			t.Errorf("entry %d changed: %+v -> %+v", i, in[i], back[i])
		}
	}
	if got := DisplayResolvers(back); got != DisplayResolvers(in) {
		t.Errorf("the text drifted: %q -> %q", DisplayResolvers(in), got)
	}
}

// TestParseResolverListReadsWhatAPersonTypes covers the shapes that reach the
// resolver box: a bare address, an address with a port, several on one line,
// a bracketed IPv6 address and a comment.
func TestParseResolverListReadsWhatAPersonTypes(t *testing.T) {
	in := "8.8.8.8\n1.1.1.1:5353, 9.9.9.9\n[2001:4860:4860::8888]\n# a comment\n8.8.8.8:53:0\n"
	got := ParseResolverList(in)
	want := []Resolver{
		{Host: "8.8.8.8", Port: 53},
		{Host: "1.1.1.1", Port: 5353},
		{Host: "9.9.9.9", Port: 53},
		{Host: "2001:4860:4860::8888", Port: 53},
		{Host: "8.8.8.8", Port: 53},
	}
	if len(got) != len(want) {
		t.Fatalf("ParseResolverList = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i].Host != want[i].Host || got[i].Port != want[i].Port {
			t.Errorf("entry %d = %+v, want %+v", i, got[i], want[i])
		}
	}
	if len(ParseResolverList("   \n# only comments\n")) != 0 {
		t.Error("comments and blanks must not produce entries")
	}
}

// TestParseResolverEntryReportsAMissingPort matters for the scanner, where a
// resolver without a port means the transport default - 853 for DNS over TLS
// and not 53.
func TestParseResolverEntryReportsAMissingPort(t *testing.T) {
	r, hasPort := ParseResolverEntry("8.8.8.8")
	if hasPort {
		t.Error("a bare address names no port")
	}
	if r.Host != "8.8.8.8" {
		t.Errorf("host = %q", r.Host)
	}

	r, hasPort = ParseResolverEntry("8.8.8.8:5353")
	if !hasPort || r.Port != 5353 {
		t.Errorf("port = %d (present %v)", r.Port, hasPort)
	}

	// The wire form carries the authoritative flag after the port.
	r, hasPort = ParseResolverEntry("8.8.8.8:53:1")
	if !hasPort || r.Port != 53 || !r.Authoritative {
		t.Errorf("wire form = %+v (present %v)", r, hasPort)
	}

	r, _ = ParseResolverEntry("[2001:4860:4860::8888]")
	if r.Host != "2001:4860:4860::8888" {
		t.Errorf("IPv6 host = %q", r.Host)
	}
}

// TestTheWireFormStillParses keeps the exported config readable: the
// slipnet:// payload carries "host:port:auth", and that has to keep working
// even though the interface no longer writes it.
func TestTheWireFormStillParses(t *testing.T) {
	got := ParseResolvers("8.8.8.8:53:0,1.1.1.1:5353:1")
	if len(got) != 2 {
		t.Fatalf("ParseResolvers = %+v", got)
	}
	if got[0].Host != "8.8.8.8" || got[0].Port != 53 || got[0].Authoritative {
		t.Errorf("first entry = %+v", got[0])
	}
	if got[1].Host != "1.1.1.1" || got[1].Port != 5353 || !got[1].Authoritative {
		t.Errorf("second entry = %+v", got[1])
	}
}

// TestPoolResolversAcceptsBothForms covers a pool saved by an older build,
// which still carries the ":53:0" tail on every line.
func TestPoolResolversAcceptsBothForms(t *testing.T) {
	s := Settings{ResolverPool: []string{"8.8.8.8:53:0", "1.1.1.1", "9.9.9.9:5353"}}
	got := s.PoolResolvers()
	if len(got) != 3 {
		t.Fatalf("PoolResolvers = %+v", got)
	}
	if got[0].Host != "8.8.8.8" || got[0].Port != 53 {
		t.Errorf("first entry = %+v", got[0])
	}
	if got[1].Host != "1.1.1.1" || got[1].Port != 53 {
		t.Errorf("second entry = %+v", got[1])
	}
	if got[2].Host != "9.9.9.9" || got[2].Port != 5353 {
		t.Errorf("third entry = %+v", got[2])
	}
}

// TestTheVerifySettingSurvivesAnOldFile covers a configuration written before
// the setting existed: the missing key must not turn the check off.
func TestTheVerifySettingSurvivesAnOldFile(t *testing.T) {
	old := `{"version":1,"settings":{"theme":"dark","proxyHost":"127.0.0.1"}}`
	if settingsHasKey([]byte(old), "verifyTunnel") {
		t.Error("an old file has no verifyTunnel key")
	}
	newer := `{"version":1,"settings":{"theme":"dark","verifyTunnel":false}}`
	if !settingsHasKey([]byte(newer), "verifyTunnel") {
		t.Error("a file with the key must report it")
	}
}

// TestDisplayResolversSkipsEmptyEntries keeps a stray blank line from
// putting a hole in the text.
func TestDisplayResolversSkipsEmptyEntries(t *testing.T) {
	got := DisplayResolvers([]Resolver{{Host: "8.8.8.8", Port: 53}, {Host: "  "}, {Host: "1.1.1.1", Port: 53}})
	if got != "8.8.8.8,1.1.1.1" {
		t.Errorf("DisplayResolvers = %q", got)
	}
	if strings.Contains(got, ":53") {
		t.Errorf("the default port leaked into the text: %q", got)
	}
}
