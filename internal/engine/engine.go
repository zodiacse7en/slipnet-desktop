// Package engine owns a single active tunnel: it builds the exit, exposes the
// local proxies, samples throughput, and re-establishes the session when the
// underlying tunnel dies.
package engine

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"sync"
	"time"

	"github.com/zodiacse7en/slipnet-desktop/internal/logx"
	"github.com/zodiacse7en/slipnet-desktop/internal/model"
	"github.com/zodiacse7en/slipnet-desktop/internal/proxy"
	"github.com/zodiacse7en/slipnet-desktop/internal/tunnel"
)

// State is the lifecycle position of the engine.
type State string

// Lifecycle states, mirroring the Android ConnectionState.
const (
	StateDisconnected State = "disconnected"
	StateConnecting   State = "connecting"
	StateConnected    State = "connected"
	StateReconnecting State = "reconnecting"
	StateError        State = "error"
)

// Sample is one second of throughput, newest last.
type Sample struct {
	When   time.Time
	UpRate int64
	DownRate int64
}

// Status is the immutable view the GUI renders.
type Status struct {
	State        State
	ProfileID    string
	ProfileName  string
	TunnelName   string
	LastError    string
	Since        time.Time
	ProxyAddr    string
	HTTPAddr     string
	DNSAddr      string
	Exit         string
	Active       int64
	Total        int64
	Failures     int64
	Up           int64
	Down         int64
	UpRate       int64
	DownRate     int64
	Retries      int
	Attempts     int
}

// HealthChecker lets a tunnel report a background failure.
type HealthChecker interface{ Err() error }

// Engine is the orchestrator.
type Engine struct {
	store *model.Store
	bus   *logx.Bus
	log   *logx.Logger

	mu        sync.RWMutex
	state     State
	status    Status
	counters  *proxy.Counters
	samples   []Sample
	exit      tunnel.Exit
	socks     *proxy.Server
	httpP     *proxy.Server
	stop      chan struct{}
	gen       int
	subs      map[chan Status]struct{}
	settings  model.Settings

	watchers map[string]*profileRuntime
	wake     *keepAwake
}

type profileRuntime struct {
	cancel context.CancelFunc
	done   chan struct{}
}

// New wires an engine to a store and a log bus.
func New(store *model.Store, bus *logx.Bus) *Engine {
	return &Engine{
		store:    store,
		bus:      bus,
		log:      bus.Logger("engine"),
		state:    StateDisconnected,
		counters: &proxy.Counters{},
		samples:  make([]Sample, 0, 121),
		stop:     make(chan struct{}),
		subs:     map[chan Status]struct{}{},
		settings: store.Settings(),
		watchers: map[string]*profileRuntime{},
		wake:     newKeepAwake(bus.Logger("keepawake")),
	}
}

// SetSettings refreshes the runtime preferences (proxy overrides, UDP policy).
func (e *Engine) SetSettings(s model.Settings) {
	e.mu.Lock()
	e.settings = s
	e.mu.Unlock()
}

// Log exposes the engine logger so other components can share the bus.
func (e *Engine) Log() *logx.Logger { return e.log }

// Bus is the shared log bus.
func (e *Engine) Bus() *logx.Bus { return e.bus }

// Status copies the current state.
func (e *Engine) Status() Status {
	e.mu.RLock()
	defer e.mu.RUnlock()
	st := e.status
	st.State = e.state
	snap := e.counters.Load()
	st.Up, st.Down = snap.Up, snap.Down
	st.Active, st.Total, st.Failures = snap.Active, snap.Total, snap.Failures
	if n := len(e.samples); n > 0 {
		st.UpRate = e.samples[n-1].UpRate
		st.DownRate = e.samples[n-1].DownRate
	}
	return st
}

// Series returns the throughput samples for the graph.
func (e *Engine) Series() []Sample {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return append([]Sample(nil), e.samples...)
}

// Subscribe receives a status snapshot on every change. The unsubscribe func
// must be called by the consumer.
func (e *Engine) Subscribe() (<-chan Status, func()) {
	ch := make(chan Status, 16)
	e.mu.Lock()
	e.subs[ch] = struct{}{}
	st := e.status
	st.State = e.state
	e.mu.Unlock()
	ch <- st
	return ch, func() {
		e.mu.Lock()
		if _, ok := e.subs[ch]; ok {
			delete(e.subs, ch)
			// Drain before closing. A closed channel keeps delivering whatever it
			// still holds, so a subscriber that cancelled during a session would
			// read the last status it had been handed as if it were live — which
			// in the GUI means repainting a stale state after unsubscribe.
			for more := true; more; {
				select {
				case <-ch:
				default:
					more = false
				}
			}
			close(ch)
		}
		e.mu.Unlock()
	}
}

func (e *Engine) publish() {
	st := e.Status()
	e.mu.RLock()
	subs := make([]chan Status, 0, len(e.subs))
	for c := range e.subs {
		subs = append(subs, c)
	}
	e.mu.RUnlock()
	for _, c := range subs {
		select {
		case c <- st:
		default:
		}
	}
}

// Connect starts a session for the profile id. It returns as soon as the
// attempt is scheduled; watch Status for the outcome.
func (e *Engine) Connect(id string) error {
	p, err := e.store.Profile(id)
	if err != nil {
		return err
	}
	return e.ConnectProfile(p)
}

// ErrBusy is returned when another profile is already active.
var ErrBusy = errors.New("a tunnel is already running; disconnect first")

// ConnectProfile starts a session for a specific profile.
func (e *Engine) ConnectProfile(p *model.Profile) error {
	if p == nil {
		return errors.New("no profile selected")
	}
	e.mu.Lock()
	if e.state == StateConnected || e.state == StateConnecting {
		e.mu.Unlock()
		return ErrBusy
	}
	e.mu.Unlock()

	if msg := p.Validate(); msg != "" {
		e.fail(p, errors.New(msg))
		return errors.New(msg)
	}

	e.store.SetActive(p.ID)
	ctx, cancel := context.WithCancel(context.Background())
	rt := &profileRuntime{cancel: cancel, done: make(chan struct{})}
	e.mu.Lock()
	for id, old := range e.watchers {
		old.cancel()
		delete(e.watchers, id)
	}
	e.watchers[p.ID] = rt
	e.state = StateConnecting
	e.status.ProfileID = p.ID
	e.status.ProfileName = p.Name
	e.status.TunnelName = p.Meta().Name
	e.status.LastError = ""
	e.status.Attempts = 0
	e.status.Retries = 0
	e.gen++
	e.mu.Unlock()
	e.counters.Reset()
	e.publish()

	go e.session(ctx, rt, p)
	return nil
}

// fail records an error state for the profile.
func (e *Engine) fail(p *model.Profile, err error) {
	e.mu.Lock()
	e.state = StateError
	e.status.LastError = err.Error()
	if p != nil {
		e.status.ProfileID = p.ID
		e.status.ProfileName = p.Name
		e.status.TunnelName = p.Meta().Name
	}
	e.mu.Unlock()
	e.log.Errorf("%v", err)
	e.publish()
}

// session keeps one profile connected, reconnecting with backoff while the
// caller has not asked for a shutdown.
func (e *Engine) session(ctx context.Context, rt *profileRuntime, p *model.Profile) {
	defer close(rt.done)
	backoff := time.Second
	for {
		err := e.attempt(ctx, p)
		if ctx.Err() != nil || e.isStopped() {
			e.teardown()
			return
		}
		if err != nil {
			e.log.Errorf("session ended: %v", err)
			// A tunnel type this build cannot run will never start on a retry, so
			// stop the loop instead of backing off forever.
			var unsup tunnel.ErrUnsupported
			if errors.As(err, &unsup) {
				e.mu.Lock()
				e.state = StateError
				e.status.LastError = err.Error()
				e.mu.Unlock()
				e.publish()
				e.teardown()
				return
			}
		}
		e.mu.Lock()
		e.status.Attempts++
		e.state = StateReconnecting
		e.status.LastError = errText(err, "tunnel closed")
		e.mu.Unlock()
		e.publish()

		select {
		case <-ctx.Done():
			e.teardown()
			return
		case <-e.stop:
			e.teardown()
			return
		case <-time.After(backoff):
		}
		backoff *= 2
		if backoff > 30*time.Second {
			backoff = 30 * time.Second
		}
		e.mu.Lock()
		e.status.Retries++
		e.mu.Unlock()
		e.log.Infof("reconnecting in %s", backoff)
	}
}

func (e *Engine) attempt(ctx context.Context, p *model.Profile) error {
	e.teardown()
	settings := e.snapshot()
	cfg, host, socksPort, httpPort := e.listenConfig(p, settings)
	gen := e.generation()

	exit, err := tunnel.Build(p, cfg)
	if err != nil {
		return err
	}
	e.mu.Lock()
	e.exit = exit
	e.status.Exit = exit.Description()
	e.status.Since = time.Now()
	e.mu.Unlock()

	dial := exit.DialContext
	socks := &proxy.Server{
		Kind:     "socks5",
		Addr:     net.JoinHostPort(host, strconv.Itoa(socksPort)),
		Dial:     dial,
		Counters: e.counters,
		AllowUDP: settings.AllowUDP,
		OnConnect: func(network, target string, err error) {
			if err != nil {
				e.log.Debugf("socks5 %s %s: %v", network, target, err)
				return
			}
			e.log.Debugf("socks5 %s %s", network, target)
		},
	}
	if err := socks.Listen(); err != nil {
		return fmt.Errorf("listen %s: %w", socks.Addr, err)
	}
	e.mu.Lock()
	e.socks = socks
	e.status.ProxyAddr = socks.BoundAddr()
	e.mu.Unlock()

	if settings.HTTPProxy {
		hp := httpPort
		if hp == 0 {
			hp = socksPort + 1
		}
		httpSrv := &proxy.Server{
			Kind:     "http",
			Addr:     net.JoinHostPort(host, strconv.Itoa(hp)),
			Dial:     dial,
			Counters: e.counters,
		}
		if err := httpSrv.Listen(); err != nil {
			e.log.Warnf("HTTP proxy disabled: %v", err)
			_ = httpSrv.Close()
		} else {
			e.mu.Lock()
			e.httpP = httpSrv
			e.status.HTTPAddr = httpSrv.BoundAddr()
			e.mu.Unlock()
		}
	}

	if dnsAddr, ok := exit.(interface{ DNSAddress() string }); ok {
		e.mu.Lock()
		e.status.DNSAddr = dnsAddr.DNSAddress()
		e.mu.Unlock()
	}

	// The tunnel library reports success as soon as the session is started, and
	// that happens before a single packet has travelled. Calling that
	// "connected" is a lie: the proxy listens and every request through it
	// fails. So the tunnel is asked to carry one real connection first.
	//
	// A profile that only encrypts DNS has no TCP path to test, so it is left
	// alone: there is nothing to carry the probe.
	if settings.VerifyTunnel && tunnel.CarriesTCP(exit) {
		if err := verifyTunnel(ctx, exit); err != nil {
			e.teardown()
			return fmt.Errorf("the tunnel did not carry any traffic: %w "+
				"(turn off \"Verify the tunnel\" in the settings if the exit only carries DNS)", err)
		}
	}

	e.mu.Lock()
	// A newer connect or a disconnect happened while this attempt was being
	// built. Publishing "connected" now would resurrect a session the user has
	// already ended, so this attempt gives up instead.
	if e.gen != gen {
		e.mu.Unlock()
		_ = socks.Close()
		_ = exit.Close()
		return errors.New("the session was superseded")
	}
	e.state = StateConnected
	e.status.LastError = ""
	blockSleep := e.settings.KeepAwake
	e.mu.Unlock()
	if blockSleep {
		// A suspended laptop drops the tunnel and the DNS session with it.
		e.wake.start()
	}
	e.publish()
	e.log.Infof("connected — SOCKS5 %s", e.Status().ProxyAddr)

	watch := time.NewTicker(10 * time.Second)
	defer watch.Stop()
	sample := time.NewTicker(time.Second)
	defer sample.Stop()

	var lastUp, lastDown int64
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-e.stop:
			return nil
		case <-sample.C:
			e.tick(&lastUp, &lastDown)
		case <-watch.C:
			if hc, ok := exit.(HealthChecker); ok {
				if err := hc.Err(); err != nil {
					return fmt.Errorf("tunnel died: %w", err)
				}
			}
		}
	}
}

// generation returns the current attempt counter, which changes whenever a
// session is started or ended.
func (e *Engine) generation() int {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.gen
}

// probeTargets are the addresses the tunnel is asked to reach before the
// session is called connected. They are public DNS servers, so an exit that
// allows DNS - the whole point of a DNS tunnel - allows them. A couple of
// HTTPS ports are in the list too, for an exit that only forwards web traffic.
var probeTargets = []string{
	"1.1.1.1:53", "8.8.8.8:53", "9.9.9.9:53", "8.8.4.4:53",
	"1.1.1.1:443", "9.9.9.9:443",
}

// verifyTunnel asks the tunnel to carry one connection. A tunnel that cannot
// do that is not connected, whatever the library says about it.
//
// The check keeps trying for a while: a DNS tunnel needs a moment to bring
// its session up, and the first attempt is often made before the session is
// ready. It gives up after a minute rather than sitting there forever.
//
// This sends one connection to a public DNS server through the exit, which
// tells that server the address of the exit. Nothing else is sent, and the
// check can be turned off in the settings.
func verifyTunnel(ctx context.Context, exit tunnel.Exit) error {
	deadline := time.Now().Add(60 * time.Second)
	var last error
	for time.Now().Before(deadline) {
		for _, target := range probeTargets {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			probeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			conn, err := exit.DialContext(probeCtx, "tcp", target)
			cancel()
			if err == nil {
				_ = conn.Close()
				return nil
			}
			last = err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(3 * time.Second):
		}
	}
	if last == nil {
		last = errors.New("no probe target could be reached")
	}
	return last
}

// listenConfig resolves the effective bind address and ports for a profile.
func (e *Engine) listenConfig(p *model.Profile, st model.Settings) (cfg tunnel.Config, host string, socksPort, httpPort int) {
	host = p.ListenHost
	if host == "" {
		host = "127.0.0.1"
	}
	if st.ProxyHost != "" {
		host = st.ProxyHost
	}
	socksPort = p.ListenPort
	if st.ProxyPort > 0 {
		socksPort = st.ProxyPort
	}
	if socksPort == 0 {
		socksPort = 10880
	}
	cfg = tunnel.Config{
		Log:      e.bus.Logger(profileTag(p)),
		Up:       &e.counters.Up,
		Down:     &e.counters.Down,
		Resolver: st.DefaultResolver,
	}
	return cfg, host, socksPort, st.HTTPPort
}

// snapshot copies the runtime preferences.
func (e *Engine) snapshot() model.Settings {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.settings
}

func profileTag(p *model.Profile) string {
	if p.Name != "" {
		return "tunnel:" + p.Name
	}
	return "tunnel:" + p.ID
}

// tick records one throughput sample.
func (e *Engine) tick(lastUp, lastDown *int64) {
	snap := e.counters.Load()
	up := snap.Up - *lastUp
	down := snap.Down - *lastDown
	*lastUp, *lastDown = snap.Up, snap.Down
	if up < 0 {
		up = 0
	}
	if down < 0 {
		down = 0
	}
	e.mu.Lock()
	e.samples = append(e.samples, Sample{When: time.Now(), UpRate: up, DownRate: down})
	if len(e.samples) > 120 {
		e.samples = e.samples[len(e.samples)-120:]
	}
	e.mu.Unlock()
	e.publish()
}

func (e *Engine) isStopped() bool {
	select {
	case <-e.stop:
		return true
	default:
		return false
	}
}

// teardown releases the exit and the listeners of the current attempt.
func (e *Engine) teardown() {
	e.wake.stop()
	e.mu.Lock()
	exit := e.exit
	socks := e.socks
	httpP := e.httpP
	e.exit = nil
	e.socks = nil
	e.httpP = nil
	e.status.ProxyAddr = ""
	e.status.HTTPAddr = ""
	e.status.DNSAddr = ""
	e.status.Exit = ""
	e.mu.Unlock()

	if socks != nil {
		_ = socks.Close()
	}
	if httpP != nil {
		_ = httpP.Close()
	}
	if exit != nil {
		_ = exit.Close()
	}
}

// Disconnect stops the session and clears the state.
//
// It returns at once. The listeners are closed right away, so the local proxy
// port is free immediately, and the sessions are left to wind down in the
// background: waiting for them here froze the whole interface for as long as
// the tunnel took to close, which is what "disconnecting is slow" meant.
func (e *Engine) Disconnect() {
	e.mu.Lock()
	runtimes := make([]*profileRuntime, 0, len(e.watchers))
	for _, rt := range e.watchers {
		runtimes = append(runtimes, rt)
	}
	e.watchers = map[string]*profileRuntime{}
	e.gen++ // any attempt still being built must not claim to be connected
	e.mu.Unlock()

	for _, rt := range runtimes {
		rt.cancel()
	}
	e.teardown()
	e.counters.Reset()
	e.mu.Lock()
	e.state = StateDisconnected
	e.status.LastError = ""
	e.status.Since = time.Time{}
	e.mu.Unlock()
	e.log.Infof("disconnected")
	e.publish()

	go func() {
		for _, rt := range runtimes {
			select {
			case <-rt.done:
			case <-time.After(8 * time.Second):
				e.log.Warnf("a session did not stop within 8s")
			}
		}
	}()
}

// Retry tears the current attempt down and lets the session loop rebuild it.
func (e *Engine) Retry() {
	e.teardown()
}

// Close stops reconnecting and releases everything. Safe to call twice.
func (e *Engine) Close() {
	e.mu.Lock()
	if e.isStopped() {
		e.mu.Unlock()
		return
	}
	close(e.stop)
	e.mu.Unlock()
	e.Disconnect()
}

func errText(err error, def string) string {
	if err == nil {
		return def
	}
	return err.Error()
}
