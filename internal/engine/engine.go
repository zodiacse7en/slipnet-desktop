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

// errRetryRequested tells the session loop that the attempt was ended on
// purpose, so it can build a new one straight away instead of backing off.
var errRetryRequested = errors.New("retry requested")

// Engine is the orchestrator.
type Engine struct {
	store *model.Store
	bus   *logx.Bus
	log   *logx.Logger

	mu       sync.RWMutex
	state    State
	status   Status
	counters *proxy.Counters
	samples  []Sample
	// statusRes is the attempt whose addresses the status shows.
	statusRes *resources
	// pending holds the attempts that have not finished releasing their
	// resources yet. A new attempt waits for them, because a tunnel that is
	// still closing can hold the local port the new one needs.
	pending  []*resources
	stop     chan struct{}
	gen      int
	subs     map[chan Status]struct{}
	settings model.Settings

	// attemptFn runs one connection attempt. It is a field so the tests can
	// put a stand-in in place of a real tunnel.
	attemptFn func(context.Context, *profileRuntime, *model.Profile) error

	watchers map[string]*profileRuntime
	wake     *keepAwake
}

// profileRuntime is one running session.
type profileRuntime struct {
	cancel context.CancelFunc
	done   chan struct{}
	// retry asks the attempt to give up and build a new one at once.
	retry chan struct{}

	mu sync.Mutex
	// res is the attempt this session is running right now. The session
	// owns it, so only this session may close it: an older session that is
	// winding down must never close the resources of a newer one.
	res *resources
}

// setResources records the attempt the session is running.
func (rt *profileRuntime) setResources(r *resources) {
	rt.mu.Lock()
	rt.res = r
	rt.mu.Unlock()
}

// clearResources forgets an attempt that has ended.
func (rt *profileRuntime) clearResources(r *resources) {
	rt.mu.Lock()
	if rt.res == r {
		rt.res = nil
	}
	rt.mu.Unlock()
}

// resources returns the attempt the session is running, if any.
func (rt *profileRuntime) resources() *resources {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	return rt.res
}

// takeResources hands the attempt's resources over and forgets them, so the
// session does not close them twice.
func (rt *profileRuntime) takeResources() *resources {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	res := rt.res
	rt.res = nil
	return res
}

// resources holds what one connection attempt built.
//
// The attempt owns its resources: it closes exactly what it created, and it
// closes it once. That matters because the tunnel close runs in the
// background, and a new attempt can need the same local port - the DNS stub
// of a DoH profile, for one - so the next attempt waits for the close to
// finish before it binds.
//
// The bookkeeping has to survive one awkward case: the tunnel is built
// asynchronously, so the attempt can be torn down while the build is still
// running. The exit then arrives after the close and has to be closed on the
// spot, without the next attempt binding the same port too early.
type resources struct {
	mu      sync.Mutex
	closed  bool
	sealed  bool
	pending int
	exit    tunnel.Exit
	socks   *proxy.Server
	httpP   *proxy.Server
	log     *logx.Logger

	once    sync.Once
	done    chan struct{}
	doneOne sync.Once
}

// newResources starts the bookkeeping for one attempt.
func newResources(log *logx.Logger) *resources {
	return &resources{done: make(chan struct{}), log: log}
}

// setExit records the tunnel exit and seals the registration.
//
// It reports false when the attempt was already torn down, in which case the
// exit is closed in the background and the caller must not use it.
func (r *resources) setExit(x tunnel.Exit) bool {
	r.mu.Lock()
	r.sealed = true
	if r.closed {
		r.pending++
		r.mu.Unlock()
		go func() {
			if err := x.Close(); err != nil {
				r.log.Debugf("closing the tunnel: %v", err)
			}
			r.finish()
		}()
		return false
	}
	r.exit = x
	r.mu.Unlock()
	return true
}

// setSocks records the SOCKS listener.
func (r *resources) setSocks(s *proxy.Server) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return false
	}
	r.socks = s
	return true
}

// setHTTP records the HTTP proxy listener.
func (r *resources) setHTTP(s *proxy.Server) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return false
	}
	r.httpP = s
	return true
}

// sealExit records that no tunnel will ever be registered. The attempt calls
// it when the build failed, so a close that happened while the build was
// still running cannot leave the bookkeeping waiting forever.
func (r *resources) sealExit() {
	r.mu.Lock()
	r.sealed = true
	r.mu.Unlock()
	r.maybeDone()
}

// finish records that one background close has ended.
func (r *resources) finish() {
	r.mu.Lock()
	r.pending--
	r.mu.Unlock()
	r.maybeDone()
}

// maybeDone closes the done channel once everything has been released.
func (r *resources) maybeDone() {
	r.mu.Lock()
	last := r.closed && r.sealed && r.pending == 0
	r.mu.Unlock()
	if last {
		r.doneOne.Do(func() { close(r.done) })
	}
}

// close releases the listeners and the tunnel.
//
// The listeners go first and immediately, so the local port is free again
// at once. The tunnel close runs in the background: the library waits for
// the session to wind down, and that wait must not hold up the interface.
func (r *resources) close(log *logx.Logger) {
	if r == nil {
		return
	}
	r.once.Do(func() {
		r.mu.Lock()
		r.closed = true
		exit, socks, httpP := r.exit, r.socks, r.httpP
		r.exit, r.socks, r.httpP = nil, nil, nil
		if exit != nil {
			r.pending++
		}
		r.mu.Unlock()

		if socks != nil {
			_ = socks.Close()
		}
		if httpP != nil {
			_ = httpP.Close()
		}
		if exit != nil {
			go func(ex tunnel.Exit) {
				if err := exit.Close(); err != nil {
					log.Debugf("closing the tunnel: %v", err)
				}
				r.finish()
			}(exit)
		}
		r.maybeDone()
	})
}

// isClosed reports whether the resources have been released.
func (r *resources) isClosed() bool {
	if r == nil {
		return true
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.closed
}

// wait blocks until the tunnel close has finished, or the timeout runs out.
func (r *resources) wait(timeout time.Duration) {
	if r == nil {
		return
	}
	select {
	case <-r.done:
	case <-time.After(timeout):
	}
}

// New wires an engine to a store and a log bus.
func New(store *model.Store, bus *logx.Bus) *Engine {
	e := &Engine{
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
	e.attemptFn = e.attempt
	return e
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
	rt := &profileRuntime{cancel: cancel, done: make(chan struct{}), retry: make(chan struct{}, 1)}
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
	defer e.forget(p.ID, rt)
	backoff := time.Second
	for {
		err := e.attemptFn(ctx, rt, p)
		if ctx.Err() != nil || e.isStopped() {
			e.teardown(rt)
			return
		}
		if errors.Is(err, errRetryRequested) {
			// The user asked for a new attempt: go straight back to work
			// instead of waiting out the backoff a failure would get.
			e.teardown(rt)
			e.mu.Lock()
			e.status.Attempts++
			e.state = StateConnecting
			e.status.LastError = ""
			e.mu.Unlock()
			e.publish()
			backoff = time.Second
			continue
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
				e.teardown(rt)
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
			e.teardown(rt)
			return
		case <-e.stop:
			e.teardown(rt)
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

// forget drops a finished session from the registry, unless a newer session
// for the same profile has already taken its place.
func (e *Engine) forget(id string, rt *profileRuntime) {
	e.mu.Lock()
	if cur, ok := e.watchers[id]; ok && cur == rt {
		delete(e.watchers, id)
	}
	e.mu.Unlock()
}

// attempt builds one tunnel and runs it until it fails or is asked to stop.
//
// The attempt owns everything it builds: when it returns, the listeners are
// closed and the tunnel is closed in the background. Nothing else may close
// them, because a newer attempt can already be using the same local port.
func (e *Engine) attempt(ctx context.Context, rt *profileRuntime, p *model.Profile) error {
	settings := e.snapshot()
	cfg, host, socksPort, httpPort := e.listenConfig(p, settings)
	gen := e.generation()

	res := newResources(e.log)
	// The session owns this attempt: it is what the session closes when the
	// user disconnects, and what the attempt itself closes when it returns.
	rt.setResources(res)
	// Whatever happens below, the attempt releases what it built.
	defer func() {
		res.close(e.log)
		rt.clearResources(res)
		e.clearStatus(res)
		// The attempt is only really over once the tunnel close has
		// finished: until then the exit can still hold the local port a
		// later attempt needs.
		go func() {
			<-res.done
			e.releasePending(res)
		}()
	}()

	// The previous attempt may still be closing its tunnel, and the new one
	// can need the same local port - the DNS stub of a DoH profile, for one.
	// Binding it while the old one holds it fails, so wait for the close.
	e.mu.Lock()
	prev := append([]*resources(nil), e.pending...)
	e.pending = append(e.pending, res)
	if e.gen == gen {
		// Only the current attempt may show its addresses in the status.
		e.statusRes = res
	}
	e.mu.Unlock()
	waitForRelease(prev, 5*time.Second)

	exit, err := tunnel.Build(p, cfg)
	if err != nil {
		// No tunnel will ever arrive, so the bookkeeping can settle.
		res.sealExit()
		return err
	}
	if !res.setExit(exit) {
		// The attempt was torn down while the tunnel was being built.
		return errors.New("the session was superseded")
	}
	e.publishStatus(gen, res, func(st *Status) {
		st.Exit = exit.Description()
		st.Since = time.Now()
	})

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
	if !res.setSocks(socks) {
		_ = socks.Close()
		return errors.New("the session was superseded")
	}
	e.publishStatus(gen, res, func(st *Status) {
		st.ProxyAddr = socks.BoundAddr()
	})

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
		} else if !res.setHTTP(httpSrv) {
			_ = httpSrv.Close()
			return errors.New("the session was superseded")
		} else {
			e.publishStatus(gen, res, func(st *Status) {
				st.HTTPAddr = httpSrv.BoundAddr()
			})
		}
	}

	if dnsAddr, ok := exit.(interface{ DNSAddress() string }); ok {
		e.publishStatus(gen, res, func(st *Status) {
			st.DNSAddr = dnsAddr.DNSAddress()
		})
	}

	// The tunnel library reports success as soon as the session is started, and
	// that happens before a single packet has travelled. Calling that
	// "connected" is a lie: the proxy listens and every request through it
	// fails. So the whole local path - the SOCKS listener, its dial and the
	// tunnel behind it - is asked to carry one real exchange first.
	//
	// A profile that only encrypts DNS has no TCP path to test, so it is left
	// alone: there is nothing to carry the probe.
	if settings.VerifyTunnel && tunnel.CarriesTCP(exit) {
		if err := verifyTunnel(ctx, socks.BoundAddr(), socks.User, socks.Pass, exit); err != nil {
			return fmt.Errorf("%w (turn off \"Verify the tunnel\" in the settings "+
				"if the exit only carries DNS)", err)
		}
	}

	e.mu.Lock()
	// A newer connect or a disconnect happened while this attempt was being
	// built. Publishing "connected" now would resurrect a session the user has
	// already ended, so this attempt gives up instead.
	if e.gen != gen {
		e.mu.Unlock()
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
		case <-rt.retry:
			// The user asked for a fresh attempt.
			return errRetryRequested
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

// clearStatus drops the addresses an attempt published, but only while that
// attempt is still the current one. A newer attempt has published its own.
func (e *Engine) clearStatus(res *resources) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.statusRes != res {
		return
	}
	e.status.ProxyAddr = ""
	e.status.HTTPAddr = ""
	e.status.DNSAddr = ""
	e.status.Exit = ""
}

// publishStatus writes to the status, but only while the attempt is still the
// current one.
//
// A superseded attempt - one that a newer connect has already replaced -
// must not publish its addresses: the user would then see the addresses of a
// tunnel that is already gone.
func (e *Engine) publishStatus(gen int, res *resources, apply func(st *Status)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.gen != gen || e.statusRes != res {
		return
	}
	apply(&e.status)
}

// releasePending drops an attempt from the pending list.
func (e *Engine) releasePending(res *resources) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for i, r := range e.pending {
		if r == res {
			e.pending = append(e.pending[:i], e.pending[i+1:]...)
			return
		}
	}
}

// waitForRelease waits for the given attempts to finish releasing what they
// built, or until the timeout runs out.
//
// The timeout covers the whole wait, not each attempt: a tunnel that takes a
// long time to wind down must not hold up the next attempt for every one of
// them in turn.
func waitForRelease(list []*resources, timeout time.Duration) {
	if len(list) == 0 {
		return
	}
	deadline := time.Now().Add(timeout)
	for _, r := range list {
		left := time.Until(deadline)
		if left <= 0 {
			return
		}
		r.wait(left)
	}
}

// generation returns the current attempt counter, which changes whenever a
// session is started or ended.
func (e *Engine) generation() int {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.gen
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
//
// Only the disconnect path calls this: it has to free the local port at
// once, while an attempt may still be running. The attempt itself closes
// what it built when it returns, so nothing else may close it - a newer
// attempt can already be using the same port.
//
// The resources are the ones the session owns. Closing the engine's
// current resources instead would tear down a newer session: an old
// session that is winding down must never close what a newer one is
// using.
func (e *Engine) teardown(rt *profileRuntime) {
	e.wake.stop()
	res := rt.takeResources()
	if res == nil {
		return
	}
	e.mu.Lock()
	if e.statusRes == res {
		e.status.ProxyAddr = ""
		e.status.HTTPAddr = ""
		e.status.DNSAddr = ""
		e.status.Exit = ""
	}
	e.mu.Unlock()

	res.close(e.log)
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
	// Each session releases its own resources: closing the engine's current
	// ones instead would tear down a session that has already taken over.
	for _, rt := range runtimes {
		e.teardown(rt)
	}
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

// Retry asks the running session to build a fresh attempt at once.
//
// The attempt in flight gives up, the tunnel is closed and a new one is built
// straight away, without the backoff a failure would get. It does nothing
// when no session is running: there is nothing to rebuild.
func (e *Engine) Retry() {
	e.mu.RLock()
	runtimes := make([]*profileRuntime, 0, len(e.watchers))
	for _, rt := range e.watchers {
		runtimes = append(runtimes, rt)
	}
	e.mu.RUnlock()
	for _, rt := range runtimes {
		select {
		case rt.retry <- struct{}{}:
		default:
			// A request is already pending: one rebuild answers both.
		}
	}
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
