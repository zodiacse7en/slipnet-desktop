package engine

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"github.com/zodiacse7en/slipnet-desktop/internal/logx"
	"github.com/zodiacse7en/slipnet-desktop/internal/model"
	"github.com/zodiacse7en/slipnet-desktop/internal/proxy"
	"github.com/zodiacse7en/slipnet-desktop/internal/tunnel"
)

func newTestEngine(t *testing.T) *Engine {
	t.Helper()
	store, err := model.OpenStore(t.TempDir())
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	e := New(store, logx.NewBus(256))
	t.Cleanup(e.Close)
	return e
}

func TestDefaultsMatchTheAndroidClient(t *testing.T) {
	e := newTestEngine(t)
	p := model.NewProfile(model.TunnelDNSTT)
	_, host, port, _ := e.listenConfig(p, model.Settings{})
	if host != "127.0.0.1" {
		t.Errorf("listen host = %q", host)
	}
	if port != 10880 {
		t.Errorf("listen port = %d, want the SlipNet default 10880", port)
	}
}

func TestSettingsOverrideTheProfilePorts(t *testing.T) {
	e := newTestEngine(t)
	p := model.NewProfile(model.TunnelDNSTT)
	p.ListenHost = "10.0.0.1"
	p.ListenPort = 1234
	st := model.Settings{ProxyHost: "127.0.0.2", ProxyPort: 9050, HTTPPort: 9051}
	cfg, host, port, httpPort := e.listenConfig(p, st)
	if host != "127.0.0.2" || port != 9050 || httpPort != 9051 {
		t.Errorf("settings did not win: %s:%d http %d", host, port, httpPort)
	}
	if cfg.Log == nil {
		t.Error("every tunnel needs a logger")
	}
	// Without an override the profile's own values are used.
	_, host, port, _ = e.listenConfig(p, model.Settings{})
	if host != "10.0.0.1" || port != 1234 {
		t.Errorf("profile values ignored: %s:%d", host, port)
	}
}

func TestStatusStartsDisconnected(t *testing.T) {
	e := newTestEngine(t)
	st := e.Status()
	if st.State != StateDisconnected {
		t.Fatalf("state = %q", st.State)
	}
	if st.Up != 0 || st.Down != 0 || st.Active != 0 || st.Retries != 0 {
		t.Errorf("counters should be zero: %+v", st)
	}
	if len(e.Series()) != 0 {
		t.Error("the throughput series should be empty before a session")
	}
}

func TestConnectRejectsUnknownProfiles(t *testing.T) {
	e := newTestEngine(t)
	if err := e.Connect("does-not-exist"); err == nil {
		t.Fatal("an unknown profile id must not connect")
	}
	if err := e.ConnectProfile(nil); err == nil {
		t.Fatal("a nil profile must not connect")
	}
	if st := e.Status(); st.State == StateConnected {
		t.Error("no connection may be reported without a profile")
	}
}

func TestInvalidProfileFailsSynchronously(t *testing.T) {
	e := newTestEngine(t)
	p := model.NewProfile(model.TunnelDNSTT) // no domain, no key
	if err := e.ConnectProfile(p); err == nil {
		t.Fatal("an incomplete profile must be refused")
	}
	st := e.Status()
	if st.State != StateError {
		t.Errorf("state = %q, want %q", st.State, StateError)
	}
	if st.LastError == "" {
		t.Error("the failure reason must be visible in the status")
	}
}

func TestUnimplementedTunnelGivesUp(t *testing.T) {
	e := newTestEngine(t)
	// Soar parses on desktop but has no core: the session must stop rather than
	// reconnect forever.
	p := model.NewProfile(model.TunnelSoar)
	p.Domain = "t.example.org"
	p.DNSTTPublicKey = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
	p.Resolvers = []model.Resolver{{Host: "127.0.0.1", Port: 53}}

	err := e.attempt(t.Context(), newRuntime(), p)
	var unsup tunnel.ErrUnsupported
	if !errors.As(err, &unsup) {
		t.Fatalf("attempt() = %v, want ErrUnsupported", err)
	}
}

// newRuntime builds the session bookkeeping an attempt needs.
func newRuntime() *profileRuntime {
	return &profileRuntime{cancel: func() {}, done: make(chan struct{}), retry: make(chan struct{}, 1)}
}

func TestSubscribeReceivesStatusUpdates(t *testing.T) {
	e := newTestEngine(t)
	ch, cancel := e.Subscribe()
	defer cancel()

	e.Disconnect()
	// Subscribe posts the current snapshot immediately, so drain until the
	// disconnected state arrives.
	deadline := time.After(3 * time.Second)
	for {
		select {
		case st := <-ch:
			if st.State == StateDisconnected {
				return
			}
		case <-deadline:
			t.Fatal("no disconnected status was published")
		}
	}
}

func TestTwoSubscribersBothGetUpdates(t *testing.T) {
	e := newTestEngine(t)
	a, cancelA := e.Subscribe()
	defer cancelA()
	b, cancelB := e.Subscribe()
	defer cancelB()

	e.Disconnect()
	for i, ch := range []<-chan Status{a, b} {
		select {
		case <-ch:
		case <-time.After(3 * time.Second):
			t.Fatalf("subscriber %d received nothing", i)
		}
	}

	// Cancelling closes the channel and must not panic on the next publish.
	cancelA()
	cancelB()
	e.Disconnect()
	if _, open := <-a; open {
		t.Error("a cancelled subscriber still receives updates")
	}
}

func TestSeriesCopyIsIndependent(t *testing.T) {
	e := newTestEngine(t)
	e.mu.Lock()
	e.samples = append(e.samples, Sample{When: time.Now(), UpRate: 5, DownRate: 7})
	e.mu.Unlock()

	s := e.Series()
	if len(s) != 1 {
		t.Fatalf("series length = %d", len(s))
	}
	s[0].UpRate = 999
	if got := e.Series()[0].UpRate; got != 5 {
		t.Error("Series() shares its backing array with the engine")
	}
	st := e.Status()
	if st.UpRate != 5 || st.DownRate != 7 {
		t.Errorf("rates come from the last sample: %+v", st)
	}
}

// TestDisconnectDoesNotWaitForTheSession covers the complaint that
// disconnecting froze the interface: the wait for the tunnel to close used to
// happen on the thread that draws the window.
func TestDisconnectDoesNotWaitForTheSession(t *testing.T) {
	e := newTestEngine(t)
	// A session that never finishes, which is what a stuck tunnel looks like.
	rt := &profileRuntime{cancel: func() {}, done: make(chan struct{})}
	e.mu.Lock()
	e.watchers["stuck"] = rt
	e.mu.Unlock()

	start := time.Now()
	e.Disconnect()
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("Disconnect took %s; the window waits with it", elapsed)
	}
	if st := e.Status(); st.State != StateDisconnected {
		t.Errorf("state = %q, want %q", st.State, StateDisconnected)
	}
	e.mu.Lock()
	left := len(e.watchers)
	e.mu.Unlock()
	if left != 0 {
		t.Errorf("%d sessions are still registered", left)
	}
}

// TestRetryStartsANewAttempt covers the "Retry now" button: it has to build
// a fresh tunnel straight away instead of only tearing the old one down.
func TestRetryStartsANewAttempt(t *testing.T) {
	e := newTestEngine(t)

	built := make(chan struct{}, 4)
	release := make(chan struct{})
	e.attemptFn = func(ctx context.Context, rt *profileRuntime, p *model.Profile) error {
		built <- struct{}{}
		select {
		case <-rt.retry:
			return errRetryRequested
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	p := model.NewProfile(model.TunnelDNSTT)
	p.Domain = "t.example.org"
	p.DNSTTPublicKey = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
	p.Resolvers = []model.Resolver{{Host: "127.0.0.1", Port: 53}}
	if err := e.ConnectProfile(p); err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer close(release)

	select {
	case <-built:
	case <-time.After(3 * time.Second):
		t.Fatal("the first attempt never started")
	}

	e.Retry()

	select {
	case <-built:
	case <-time.After(3 * time.Second):
		t.Fatal("the retry did not start a new attempt")
	}
}

// TestRetryKeepsTheSessionUsable covers the other half of the retry: the
// session must not be left in a state where a new connect is refused. The
// button used to call Retry and then Connect, and the second call was turned
// away with "a tunnel is already running" while the tunnel was working.
func TestRetryKeepsTheSessionUsable(t *testing.T) {
	e := newTestEngine(t)

	release := make(chan struct{})
	e.attemptFn = func(ctx context.Context, rt *profileRuntime, p *model.Profile) error {
		select {
		case <-rt.retry:
			return errRetryRequested
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	p := model.NewProfile(model.TunnelDNSTT)
	p.Domain = "t.example.org"
	p.DNSTTPublicKey = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
	p.Resolvers = []model.Resolver{{Host: "127.0.0.1", Port: 53}}
	if err := e.ConnectProfile(p); err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer close(release)

	// The engine reports the session as running, so a second connect must be
	// refused - that is what made the retry button fail.
	if err := e.ConnectProfile(p); !errors.Is(err, ErrBusy) {
		t.Fatalf("a second connect returned %v, want ErrBusy", err)
	}

	e.Retry()
	// The session is still the one that owns the profile, so the profile is
	// not handed to a second one.
	e.mu.RLock()
	sessions := len(e.watchers)
	e.mu.RUnlock()
	if sessions != 1 {
		t.Errorf("%d sessions are running, want 1", sessions)
	}
}

// TestRetryWithoutASessionDoesNothing covers the retry on an idle engine: it
// must not start a tunnel on its own.
func TestRetryWithoutASessionDoesNothing(t *testing.T) {
	e := newTestEngine(t)
	e.Retry()
	if st := e.Status(); st.State != StateDisconnected {
		t.Errorf("state = %q, want %q", st.State, StateDisconnected)
	}
}

// TestAnOldSessionDoesNotCloseTheNewerOne covers the ownership rule: a
// session that is winding down must only release what it built. Closing the
// engine's current resources instead would tear down the tunnel of the
// session that has already taken over.
func TestAnOldSessionDoesNotCloseTheNewerOne(t *testing.T) {
	e := newTestEngine(t)

	old := newRuntime()
	recent := newRuntime()

	oldRes := newResources(e.log)
	recentRes := newResources(e.log)
	old.setResources(oldRes)
	recent.setResources(recentRes)

	e.mu.Lock()
	e.statusRes = recentRes
	e.status.ProxyAddr = "127.0.0.1:10880"
	e.mu.Unlock()

	e.teardown(old)

	if oldRes.isClosed() == false {
		t.Error("the old session's own resources were not released")
	}
	if recentRes.isClosed() {
		t.Error("the old session closed the resources of the newer one")
	}
	if st := e.Status(); st.ProxyAddr != "127.0.0.1:10880" {
		t.Errorf("the newer session's address was cleared: %+v", st)
	}
}

// TestDisconnectReleasesEverySession covers the disconnect path: every
// session that is registered must let go of what it built, not just the one
// the engine happens to consider current.
func TestDisconnectReleasesEverySession(t *testing.T) {
	e := newTestEngine(t)

	first := newRuntime()
	second := newRuntime()
	firstRes := newResources(e.log)
	secondRes := newResources(e.log)
	first.setResources(firstRes)
	second.setResources(secondRes)

	e.mu.Lock()
	e.watchers["a"] = first
	e.watchers["b"] = second
	e.statusRes = secondRes
	e.mu.Unlock()

	e.Disconnect()

	if !firstRes.isClosed() {
		t.Error("the first session kept its resources")
	}
	if !secondRes.isClosed() {
		t.Error("the second session kept its resources")
	}
}

// TestTheStatusIsNotOverwrittenByASupersededAttempt covers the other half of
// the ownership rule: an attempt that a newer connect has already replaced
// must not publish its addresses, or the user would see the address of a
// tunnel that is already gone.
func TestTheStatusIsNotOverwrittenByASupersededAttempt(t *testing.T) {
	e := newTestEngine(t)

	old := newResources(e.log)
	recent := newResources(e.log)
	e.mu.Lock()
	e.statusRes = recent
	e.status.ProxyAddr = "127.0.0.1:10880"
	oldGen := e.gen
	e.mu.Unlock()

	// The generation moved on, so this attempt is the superseded one.
	e.publishStatus(oldGen+1, old, func(st *Status) {
		st.ProxyAddr = "127.0.0.1:9999"
	})

	if st := e.Status(); st.ProxyAddr != "127.0.0.1:10880" {
		t.Errorf("a superseded attempt published its address: %+v", st)
	}
}

// fakeExit is a tunnel that either carries everything or nothing.
type fakeExit struct{ fail bool }

func (f *fakeExit) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	if f.fail {
		return nil, errors.New("the path is dead")
	}
	conn, peer := net.Pipe()
	go peer.Close()
	return conn, nil
}
func (f *fakeExit) Description() string { return "fake" }
func (f *fakeExit) Close() error       { return nil }

// fakeDNSServer answers DNS questions over TCP the way RFC 7766 asks for: a
// two byte length in front of the message. It returns the address it listens
// on.
func fakeDNSServer(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				var head [2]byte
				if _, err := io.ReadFull(conn, head[:]); err != nil {
					return
				}
				query := make([]byte, binary.BigEndian.Uint16(head[:]))
				if _, err := io.ReadFull(conn, query); err != nil {
					return
				}
				answer := fakeDNSAnswer(query)
				frame := binary.BigEndian.AppendUint16(nil, uint16(len(answer)))
				frame = append(frame, answer...)
				_, _ = conn.Write(frame)
			}()
		}
	}()
	return ln.Addr().String()
}

// fakeDNSAnswer answers the question with a single A record.
func fakeDNSAnswer(query []byte) []byte {
	if len(query) < 12 {
		return query
	}
	header := make([]byte, 12)
	copy(header, query)
	header[2] |= 0x80 // this is a response
	binary.BigEndian.PutUint16(header[4:], 1)
	question := query[12:]
	record := []byte{
		0xc0, 0x0c, // the name of the question
		0x00, 0x01, // type A
		0x00, 0x01, // class IN
		0x00, 0x00, 0x00, 0x3c, // TTL
		0x00, 0x04, // four bytes of address
		93, 184, 216, 34,
	}
	out := append(header, question...)
	return append(out, record...)
}

// startSocks starts a local SOCKS5 listener that dials through the given
// function, the way the engine sets it up, and returns its address.
func startSocks(t *testing.T, dial proxy.Dialer) string {
	t.Helper()
	srv := &proxy.Server{Kind: "socks5", Addr: "127.0.0.1:0", Dial: dial}
	if err := srv.Listen(); err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	return srv.BoundAddr()
}

// TestVerifyTunnelRefusesADeadPath covers the "connected" that was reported
// while nothing worked: the tunnel has to carry a real exchange before the
// session counts as connected.
func TestVerifyTunnelRefusesADeadPath(t *testing.T) {
	dead := startSocks(t, func(ctx context.Context, network, addr string) (net.Conn, error) {
		return nil, errors.New("the path is dead")
	})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := verifyTunnel(ctx, dead, "", "", &fakeExit{fail: true}); err == nil {
		t.Error("a path that carries nothing must not pass the check")
	}
}

// TestVerifyTunnelAcceptsAWorkingPath is the other half: a tunnel that
// carries a connection is connected.
func TestVerifyTunnelAcceptsAWorkingPath(t *testing.T) {
	dns := fakeDNSServer(t)
	// The tunnel is the dial behind the local proxy: every target lands on
	// the fake DNS server.
	live := startSocks(t, func(ctx context.Context, network, addr string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", dns)
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := verifyTunnel(ctx, live, "", "", &fakeExit{}); err != nil {
		t.Errorf("a working path was refused: %v", err)
	}
}

// TestVerifyTunnelNeedsTheAnswer proves the check asks a real question: a
// path that opens the connection but never answers is not a working path.
func TestVerifyTunnelNeedsTheAnswer(t *testing.T) {
	// A listener that accepts and stays silent.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				// Hold the connection open without answering.
				time.Sleep(2 * time.Second)
				conn.Close()
			}()
		}
	}()
	silent := startSocks(t, func(ctx context.Context, network, addr string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", ln.Addr().String())
	})
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if err := verifyTunnel(ctx, silent, "", "", &fakeExit{}); err == nil {
		t.Error("a path that never answers must not pass the check")
	}
}

// TestVerifyTunnelGivesUpWhenTheContextEnds keeps the check bounded: a tunnel
// that never answers must not hold the connect open forever.
func TestVerifyTunnelGivesUpWhenTheContextEnds(t *testing.T) {
	dead := startSocks(t, func(ctx context.Context, network, addr string) (net.Conn, error) {
		return nil, errors.New("the path is dead")
	})
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := verifyTunnel(ctx, dead, "", "", &fakeExit{fail: true})
	if err == nil {
		t.Fatal("the check passed a dead path")
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Errorf("the check took %s to give up", elapsed)
	}
}
