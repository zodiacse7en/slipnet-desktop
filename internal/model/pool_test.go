package model

import (
	"path/filepath"
	"testing"
)

func TestPoolResolversParsesStoredLines(t *testing.T) {
	st := Settings{ResolverPool: []string{
		"8.8.8.8",
		"1.1.1.1:5353",
		"2001:4860:4860::8888:53:1",
		"# a comment that must not become a resolver",
	}}
	got := st.PoolResolvers()
	if len(got) != 3 {
		t.Fatalf("PoolResolvers gave %d entries (%+v), want 3", len(got), got)
	}
	if got[0].Host != "8.8.8.8" || got[0].Port != 53 {
		t.Errorf("first = %+v, want 8.8.8.8:53", got[0])
	}
	if got[1].Host != "1.1.1.1" || got[1].Port != 5353 {
		t.Errorf("second = %+v, want 1.1.1.1:5353", got[1])
	}
	// The IPv6 case is the one a naive split-on-colon loses entirely.
	if got[2].Host != "2001:4860:4860::8888" || got[2].Port != 53 || !got[2].Authoritative {
		t.Errorf("third = %+v, want 2001:4860:4860::8888:53 authoritative", got[2])
	}
}

func TestMergeResolversDedupesAndKeepsOrder(t *testing.T) {
	base := []Resolver{{Host: "8.8.8.8", Port: 53}}
	extra := []Resolver{
		{Host: "8.8.8.8", Port: 53}, // already listed
		{Host: "1.1.1.1", Port: 53},
		{Host: "2001:4860:4860::8888", Port: 53},
		{Host: ""}, // blank line from a pasted list
	}
	got := MergeResolvers(base, extra, 0)
	if len(got) != 3 {
		t.Fatalf("merged %d resolvers (%+v), want 3", len(got), got)
	}
	if got[0].Host != "8.8.8.8" {
		t.Errorf("the profile's own resolver must stay first, got %q", got[0].Host)
	}
	if got[2].Host != "2001:4860:4860::8888" {
		t.Errorf("IPv6 resolver lost: %+v", got[2])
	}

	// The profile list is what a DNS tunnel rotates over; a cap keeps a paste of a
	// hundred public resolvers from slowing every query down.
	if capped := MergeResolvers(base, extra, 2); len(capped) != 2 {
		t.Errorf("capped merge = %d, want 2", len(capped))
	}
}

func TestPoolSurvivesTheSettingsFile(t *testing.T) {
	dir := t.TempDir()
	s, err := OpenStore(dir)
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	st := s.Settings()
	st.ResolverPool = []string{"9.9.9.9:53", "[2001:4860:4860::8888]:53:1"}
	s.SetSettings(st)
	if err := s.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}

	again, err := OpenStore(filepath.Clean(dir))
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	got := again.Settings().ResolverPool
	if len(got) != 2 || got[0] != "9.9.9.9:53" || got[1] != "[2001:4860:4860::8888]:53:1" {
		t.Fatalf("pool after reload = %v", got)
	}
	// Reading it back as resolvers must give the same addresses, bracketing and all.
	rs := again.Settings().PoolResolvers()
	if len(rs) != 2 || rs[1].Host != "2001:4860:4860::8888" || !rs[1].Authoritative {
		t.Fatalf("PoolResolvers after reload = %+v", rs)
	}
}
