package tunnel

import (
	"errors"
	"strings"
	"testing"

	"github.com/zodiacse7en/slipnet-desktop/internal/model"
)

// TestTheResolverListFallsBackToPlainDNS covers the conversion that makes a
// tunnel survive a network that refuses the transport the profile asked for:
// a TCP list becomes a plain list, and a DoT list becomes a plain list too.
func TestTheResolverListFallsBackToPlainDNS(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"tcp", "tcp://8.8.8.8:53", "8.8.8.8:53"},
		{"dot", "tls://8.8.8.8:853", "8.8.8.8:53"},
		{"dot on the default port", "tls://1.1.1.1:53", "1.1.1.1:53"},
		{"a list of both", "tcp://8.8.8.8:53,tls://1.1.1.1:853", "8.8.8.8:53,1.1.1.1:53"},
		// A DoT resolver on a port of its own keeps it: the plain resolver
		// the user picked is the one that serves it. Only the standard DoT
		// port maps onto the standard plain port.
		{"dot on a port of its own", "tls://127.0.0.1:8853", "127.0.0.1:8853"},
		{"dot over IPv6", "tls://[2001:db8::1]:853", "[2001:db8::1]:53"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := udpFallback(tc.in)
			if !ok {
				t.Fatalf("udpFallback(%q) found no fallback", tc.in)
			}
			if got != tc.want {
				t.Errorf("udpFallback(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

// TestThereIsNoFallbackWhenThereIsNothingToFallBackTo covers the cases where
// trying UDP would be wrong: a list that is already plain, and a DoH URL,
// which has no UDP counterpart at all.
func TestThereIsNoFallbackWhenThereIsNothingToFallBackTo(t *testing.T) {
	cases := []struct {
		name string
		in   string
	}{
		{"an empty list", ""},
		{"a plain list", "8.8.8.8:53"},
		{"a DoH url", "https://dns.google/dns-query"},
		{"a DoH url in a list", "https://dns.google/dns-query,tcp://8.8.8.8:53"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got, ok := udpFallback(tc.in); ok {
				t.Errorf("udpFallback(%q) = %q, want no fallback", tc.in, got)
			}
		})
	}
}

// TestTheTunnelFallsBackToPlainDNS covers the retry itself: when the
// transport the profile asked for is refused, the tunnel is built again over
// plain DNS rather than the attempt being given up.
func TestTheTunnelFallsBackToPlainDNS(t *testing.T) {
	p := model.NewProfile(model.TunnelDNSTT)
	p.DNSTransport = "tcp"
	p.Resolvers = []model.Resolver{{Host: "8.8.8.8", Port: 53}}

	var tried []string
	tunnel, err := startTunnel(p, Config{}, "tcp://8.8.8.8:53", "127.0.0.1:1",
		func(addr string) (dnsTunnel, error) {
			tried = append(tried, addr)
			if strings.HasPrefix(addr, "tcp://") {
				return nil, errors.New("access denied")
			}
			return &fakeDNSTunnel{}, nil
		})
	if err != nil {
		t.Fatalf("startTunnel: %v", err)
	}
	if tunnel == nil {
		t.Fatal("the fallback produced no tunnel")
	}
	want := []string{"tcp://8.8.8.8:53", "8.8.8.8:53"}
	if len(tried) != len(want) {
		t.Fatalf("tried %v, want %v", tried, want)
	}
	for i := range want {
		if tried[i] != want[i] {
			t.Errorf("attempt %d used %q, want %q", i, tried[i], want[i])
		}
	}
}

// TestTheTunnelDoesNotFallBackWhenPlainDNSFailsToo covers the other half:
// when the fallback fails as well, the attempt is given up and the original
// error - the one about the transport the profile asked for - is reported.
func TestTheTunnelDoesNotFallBackWhenPlainDNSFailsToo(t *testing.T) {
	p := model.NewProfile(model.TunnelDNSTT)
	p.DNSTransport = "tcp"

	refused := errors.New("access denied")
	_, err := startTunnel(p, Config{}, "tcp://8.8.8.8:53", "127.0.0.1:1",
		func(string) (dnsTunnel, error) {
			return nil, refused
		})
	if err == nil {
		t.Fatal("the attempt must fail when both transports are refused")
	}
	if !errors.Is(err, refused) {
		t.Errorf("the error is %v, want the refused-transport one", err)
	}
}

// TestTheTunnelKeepsTheRequestedTransportWhenItWorks covers the normal case:
// nothing is retried when the first attempt succeeds.
func TestTheTunnelKeepsTheRequestedTransportWhenItWorks(t *testing.T) {
	p := model.NewProfile(model.TunnelDNSTT)
	p.DNSTransport = "tcp"

	tries := 0
	tunnel, err := startTunnel(p, Config{}, "tcp://8.8.8.8:53", "127.0.0.1:1",
		func(addr string) (dnsTunnel, error) {
			tries++
			return &fakeDNSTunnel{}, nil
		})
	if err != nil {
		t.Fatalf("startTunnel: %v", err)
	}
	if tunnel == nil {
		t.Fatal("no tunnel was built")
	}
	if tries != 1 {
		t.Errorf("the tunnel was started %d times, want 1", tries)
	}
}

// TestDoHHasNoPlainFallback covers the DoH case: a DoH URL has no UDP
// counterpart, so the attempt must not be retried with a broken address.
func TestDoHHasNoPlainFallback(t *testing.T) {
	p := model.NewProfile(model.TunnelDNSTT)
	p.DNSTransport = "doh"

	tries := 0
	_, err := startTunnel(p, Config{}, "https://dns.google/dns-query", "127.0.0.1:1",
		func(string) (dnsTunnel, error) {
			tries++
			return nil, errors.New("access denied")
		})
	if err == nil {
		t.Fatal("the attempt must fail when DoH is refused")
	}
	if tries != 1 {
		t.Errorf("the tunnel was started %d times, want 1", tries)
	}
}

// fakeDNSTunnel is a tunnel that does nothing.
type fakeDNSTunnel struct{}

func (f *fakeDNSTunnel) Start() error { return nil }
func (f *fakeDNSTunnel) Stop()        {}
func (f *fakeDNSTunnel) IsRunning() bool {
	return true
}
