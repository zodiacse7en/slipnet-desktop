package scanner

import (
	"net"
	"strings"
	"testing"
	"time"
)

func TestBuiltInList(t *testing.T) {
	list := BuiltIn()
	if len(list) < 20 {
		t.Fatalf("the embedded list has %d entries; it should carry a useful set", len(list))
	}
	seen := map[string]bool{}
	for _, entry := range list {
		if seen[entry] {
			t.Fatalf("duplicate entry %q", entry)
		}
		seen[entry] = true
		host := entry
		if h, p, err := net.SplitHostPort(entry); err == nil {
			host = h
			if n := atoiSafe(p); n <= 0 || n > 65535 {
				t.Errorf("%q has a bogus port", entry)
			}
		}
		if ip := net.ParseIP(host); ip == nil {
			t.Errorf("%q is neither an IP nor an IP:port", entry)
		}
	}
}

func TestParseList(t *testing.T) {
	in := "  8.8.8.8\n1.1.1.1:53 , 9.9.9.9 ;\n# comment line\n8.8.8.8\n" +
		"198.51.100.7 # inline comment\n\n"
	got := ParseList(in)
	want := []string{"8.8.8.8", "1.1.1.1:53", "9.9.9.9", "198.51.100.7"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("ParseList = %v, want %v", got, want)
	}
	if len(ParseList("   \n#only comments\n")) != 0 {
		t.Error("comments and blanks must not produce entries")
	}
}

func TestChecksTagsAndScore(t *testing.T) {
	all := Checks{Reachable: true, TXT: true, EDNS: true, NoHijack: true, LargeReply: true, Fast: true}
	if all.Passed() != 6 {
		t.Errorf("Passed = %d, want 6", all.Passed())
	}
	tags := all.Tags()
	for _, want := range []string{"reach", "txt", "edns", "no-hijack", "large", "fast"} {
		if !strings.Contains(tags, want) {
			t.Errorf("Tags() = %q, missing %q", tags, want)
		}
	}
	if strings.Contains(tags, "-") {
		t.Errorf("Tags() = %q, a passing check must not be marked with -", tags)
	}

	none := Checks{}
	if none.Passed() != 0 {
		t.Errorf("Passed = %d, want 0", none.Passed())
	}
	if !strings.HasPrefix(none.Tags(), "-reach") {
		t.Errorf("Tags() = %q, want the failures marked", none.Tags())
	}

	partial := Checks{Reachable: true, TXT: true, Fast: true}
	if partial.Passed() != 3 {
		t.Errorf("Passed = %d, want 3", partial.Passed())
	}
	if !strings.Contains(partial.Tags(), "-edns") {
		t.Errorf("Tags() = %q", partial.Tags())
	}
}

func TestSortPrefersScoreThenE2EThenLatency(t *testing.T) {
	rows := []Result{
		{Resolver: "slow-good", Score: 5, LatencyMs: 800},
		{Resolver: "fast-good", Score: 5, LatencyMs: 20},
		{Resolver: "best", Score: 6, LatencyMs: 500},
		{Resolver: "weak-e2e", Score: 5, LatencyMs: 30, E2E: true},
		{Resolver: "meh", Score: 2, LatencyMs: 5},
	}
	Sort(rows)
	if rows[0].Resolver != "best" {
		t.Fatalf("first = %q, want the highest score", rows[0].Resolver)
	}
	if rows[1].Resolver != "weak-e2e" {
		t.Fatalf("second = %q, want the equal-scored resolver that passed E2E", rows[1].Resolver)
	}
	if rows[1].Score != rows[2].Score || rows[1].E2E == rows[2].E2E {
		t.Fatalf("E2E must break ties before latency")
	}
	if rows[2].Resolver != "fast-good" || rows[3].Resolver != "slow-good" {
		t.Errorf("latency ordering wrong: %q then %q", rows[2].Resolver, rows[3].Resolver)
	}
	if rows[len(rows)-1].Resolver != "meh" {
		t.Error("the weakest resolver must sort last")
	}
}

func TestResultLine(t *testing.T) {
	r := Result{Resolver: "8.8.8.8", Score: 6, LatencyMs: 12, Checks: Checks{
		Reachable: true, TXT: true, EDNS: true, NoHijack: true, LargeReply: true, Fast: true,
	}}
	line := r.Line()
	if !strings.Contains(line, "8.8.8.8") || !strings.Contains(line, "6/6") {
		t.Errorf("Line() = %q", line)
	}
	failed := Result{Resolver: "9.9.9.9", Error: "timeout"}
	if !strings.Contains(failed.Line(), "timeout") {
		t.Errorf("Line() for a failure = %q", failed.Line())
	}
}

func TestOptionsDefaults(t *testing.T) {
	o := Options{}
	o.normalize()
	if o.Concurrency != 16 || o.Timeout != 4*time.Second || o.Transport != "udp" {
		t.Errorf("defaults: %+v", o)
	}
	o2 := Options{Concurrency: 3, Timeout: time.Second, Transport: "dot", FastLatencyMs: 100}
	o2.normalize()
	if o2.Concurrency != 3 || o2.Timeout != time.Second || o2.Transport != "dot" || o2.FastLatencyMs != 100 {
		t.Errorf("explicit values were overwritten: %+v", o2)
	}
}

func TestNormalizeResolver(t *testing.T) {
	cases := map[string]string{
		"8.8.8.8":        "8.8.8.8:53",
		"8.8.8.8:5353":   "8.8.8.8:5353",
		"[::1]:53":       "[::1]:53",
		"  1.1.1.1  ":    "1.1.1.1:53",
		"":               "",
	}
	for in, want := range cases {
		if got := normalizeResolver(in); got != want {
			t.Errorf("normalizeResolver(%q) = %q, want %q", in, got, want)
		}
	}
}

func atoiSafe(s string) int {
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			return -1
		}
		n = n*10 + int(r-'0')
	}
	return n
}
