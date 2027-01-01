// Package scanner discovers DNS resolvers that can actually carry a SlipNet
// tunnel: reachable, TXT-capable, EDNS-friendly, not hijacking NXDOMAIN, and
// fast enough to be worth using.
package scanner

import (
	_ "embed"
	"context"
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zodiacse7en/slipnet-desktop/internal/dnsx"
	"github.com/zodiacse7en/slipnet-desktop/internal/logx"
	"github.com/zodiacse7en/slipnet-desktop/internal/model"
)

//go:embed resolvers.txt
var builtInList []byte

// Checks are the six properties a resolver is scored on.
type Checks struct {
	Reachable bool
	TXT       bool
	EDNS      bool
	NoHijack  bool
	LargeReply bool
	Fast      bool
}

// Passed counts the checks that succeeded (0-6).
func (c Checks) Passed() int {
	n := 0
	for _, v := range []bool{c.Reachable, c.TXT, c.EDNS, c.NoHijack, c.LargeReply, c.Fast} {
		if v {
			n++
		}
	}
	return n
}

// Tags renders the check matrix as "reach txt edns clean large fast" with a "-"
// prefix on the ones that failed, e.g. "-reach edns clean".
//
// The names deliberately contain no hyphen: the marker would otherwise be
// ambiguous, since "-no-hijack" reads as a failed "-no".
func (c Checks) Tags() string {
	names := []struct {
		ok   bool
		name string
	}{
		{c.Reachable, "reach"},
		{c.TXT, "txt"},
		{c.EDNS, "edns"},
		{c.NoHijack, "clean"},
		{c.LargeReply, "large"},
		{c.Fast, "fast"},
	}
	var out []string
	for _, n := range names {
		if n.ok {
			out = append(out, n.name)
		} else {
			out = append(out, "-"+n.name)
		}
	}
	return strings.Join(out, " ")
}

// Result is one resolver's verdict.
type Result struct {
	Resolver   string
	LatencyMs  int
	Score      int
	Checks     Checks
	AnswerType string
	ReplyBytes int
	EDNS       bool
	Error      string
	// UDP and TCP record which transports answered. In the "both" mode every
	// resolver is asked over both, and the row says which of them worked.
	UDP bool
	TCP bool
	// E2E fills in when end-to-end tunnel testing was requested.
	E2E        bool
	E2ELatency int
	E2EDetail  string
}

// Transports renders the transports that answered, e.g. "udp+tcp".
func (r Result) Transports() string {
	var out []string
	if r.UDP {
		out = append(out, "udp")
	}
	if r.TCP {
		out = append(out, "tcp")
	}
	if len(out) == 0 {
		return "—"
	}
	return strings.Join(out, "+")
}

// Line is a compact human-readable summary for the log.
func (r Result) Line() string {
	verdict := r.Checks.Tags()
	if r.Error != "" {
		verdict = r.Error
	}
	return fmt.Sprintf("%-22s %d/6 %5dms %s", r.Resolver, r.Score, r.LatencyMs, verdict)
}

// Options configures a scan run.
type Options struct {
	// Domain is the tunnel zone; queries are made against it so the answers
	// follow the same path tunnel packets will take.
	Domain string
	// Resolvers are "1.2.3.4" or "1.2.3.4:53" strings.
	Resolvers []string
	// Transport is udp, tcp, dot, doh or both. The "both" mode asks every
	// resolver over UDP and over TCP and reports which of them answered.
	Transport string
	// DoHURL is required when Transport is doh.
	DoHURL string
	// Concurrency is how many resolvers are probed at once (default 16).
	Concurrency int
	// Timeout bounds a single probe (default 4s).
	Timeout time.Duration
	// FastLatencyMs is the threshold for the "fast" check (default 900).
	FastLatencyMs int
}

func (o *Options) normalize() {
	if o.Concurrency <= 0 {
		o.Concurrency = 16
	}
	if o.Timeout <= 0 {
		o.Timeout = 4 * time.Second
	}
	if o.FastLatencyMs <= 0 {
		o.FastLatencyMs = 900
	}
	if o.Transport == "" {
		o.Transport = "udp"
	}
	if o.Domain == "" {
		o.Domain = "google.com"
	}
}

// Scanner runs probes against a resolver set.
type Scanner struct {
	opts Options
	log  *logx.Logger
	done atomic.Bool
}

// New creates a scanner for the given options.
func New(opts Options, log *logx.Logger) *Scanner {
	opts.normalize()
	return &Scanner{opts: opts, log: log}
}

// Total is the number of resolvers in the run.
func (s *Scanner) Total() int { return len(s.opts.Resolvers) }

// Cancelled reports whether the run was stopped.
func (s *Scanner) Cancelled() bool { return s.done.Load() }

// serverFor builds the transport for one resolver.
func (s *Scanner) serverFor(resolver, transport string) *dnsx.Server {
	def := "53"
	if transport == "dot" || transport == "tls" {
		def = "853"
	}
	return &dnsx.Server{
		Addr:      resolverAddr(resolver, def),
		Transport: transport,
		DoHURL:    s.opts.DoHURL,
		Timeout:   s.opts.Timeout,
	}
}

// resolverAddr turns one resolver entry into an address the dialer can use.
//
// The entries reach the scanner in several shapes: what a person typed
// ("8.8.8.8"), what the profile holds ("8.8.8.8:53:0", with the
// authoritative flag) and the bare IPv6 form ("2001:4860:4860::8888").
// Handing the second one straight to the dialer produced "8.8.8.8:53:0:53",
// because the flag is not part of an address - every probe failed and the
// scan came back empty, which is what the resolver box looked like.
//
// The default port is used only for an entry that names no port at all.
func resolverAddr(entry, defaultPort string) string {
	entry = strings.TrimSpace(entry)
	if entry == "" {
		return ""
	}
	if strings.Contains(entry, "://") {
		return entry
	}
	r, hasPort := model.ParseResolverEntry(entry)
	if r.Host == "" {
		return entry
	}
	port := defaultPort
	if hasPort && r.Port > 0 {
		port = strconv.Itoa(r.Port)
	}
	return net.JoinHostPort(r.Host, port)
}

// Run probes every resolver and returns the results sorted best first. onResult
// is called from worker goroutines as each resolver finishes, so a UI can
// stream the table.
func (s *Scanner) Run(ctx context.Context, onResult func(Result)) []Result {
	var (
		mu    sync.Mutex
		out   []Result
		sem   = make(chan struct{}, s.opts.Concurrency)
		wg    sync.WaitGroup
	)
	for _, r := range s.opts.Resolvers {
		r = strings.TrimSpace(r)
		if r == "" {
			continue
		}
		wg.Add(1)
		go func(resolver string) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-sem }()
			if ctx.Err() != nil || s.done.Load() {
				return
			}
			res := s.probe(ctx, resolver)
			if s.log != nil {
				if res.Error != "" {
					s.log.Debugf("%s", res.Line())
				} else {
					s.log.Infof("%s", res.Line())
				}
			}
			mu.Lock()
			out = append(out, res)
			mu.Unlock()
			if onResult != nil {
				onResult(res)
			}
		}(r)
	}
	wg.Wait()
	Sort(out)
	return out
}

// Cancel stops workers between probes.
func (s *Scanner) Cancel() { s.done.Store(true) }

func (s *Scanner) probe(ctx context.Context, resolver string) Result {
	if s.opts.Transport == "both" {
		return s.probeBoth(ctx, resolver)
	}
	res := s.probeWith(ctx, resolver, s.opts.Transport)
	switch s.opts.Transport {
	case "tcp":
		res.TCP = res.Error == ""
	case "dot", "tls":
		// DoT is a TCP transport, but over TLS: it is reported as TCP.
		res.TCP = res.Error == ""
	default:
		res.UDP = res.Error == ""
	}
	return res
}

// probeBoth asks the resolver over UDP and over TCP at the same time and
// reports the one that answered.
//
// A network that blocks DNS over TCP is common - it is what an "access
// denied" on a TCP connection usually means - and a resolver that answers
// over UDP only is still worth having. The row says which transport it was.
func (s *Scanner) probeBoth(ctx context.Context, resolver string) Result {
	var wg sync.WaitGroup
	var udpRes, tcpRes Result
	wg.Add(2)
	go func() {
		defer wg.Done()
		udpRes = s.probeWith(ctx, resolver, "udp")
	}()
	go func() {
		defer wg.Done()
		tcpRes = s.probeWith(ctx, resolver, "tcp")
	}()
	wg.Wait()

	udpOK := udpRes.Error == ""
	tcpOK := tcpRes.Error == ""
	base := udpRes
	if !udpOK && tcpOK {
		base = tcpRes
	} else if !udpOK && !tcpOK {
		// Neither answered: the UDP failure is the one worth reporting,
		// because UDP is what the tunnel uses.
		base.Error = udpRes.Error
	}
	base.UDP = udpOK
	base.TCP = tcpOK
	return base
}

func (s *Scanner) probeWith(ctx context.Context, resolver, transport string) Result {
	res := Result{Resolver: resolver}
	srv := s.serverFor(resolver, transport)
	probeCtx, cancel := context.WithTimeout(ctx, s.opts.Timeout*4)
	defer cancel()

	// 1. Reachable: an A query for the tunnel domain must be answered.
	start := time.Now()
	msg := dnsx.BuildQuery(s.opts.Domain, dnsx.TypeA, 0)
	reply, err := srv.Query(probeCtx, msg)
	if err != nil {
		res.Error = fmt.Sprintf("unreachable: %v", err)
		return res
	}
	res.LatencyMs = int(time.Since(start) / time.Millisecond)
	parsed, perr := dnsx.Parse(reply)
	if perr != nil {
		res.Error = "malformed reply"
		return res
	}
	res.Checks.Reachable = parsed.Response
	if len(parsed.Answers) > 0 {
		res.AnswerType = dnsx.StringFromType(parsed.Answers[0].Type)
	}
	res.ReplyBytes = len(reply)

	// 2. TXT records must not be blocked: tunnels move data inside TXT answers.
	txtMsg := dnsx.BuildQuery(s.opts.Domain, dnsx.TypeTXT, 0)
	txtReply, err := srv.Query(probeCtx, txtMsg)
	if err == nil {
		if m, perr := dnsx.Parse(txtReply); perr == nil && m.Response {
			switch m.RCode {
			case dnsx.RCodeNoError, dnsx.RCodeNXDomain:
				res.Checks.TXT = true
			}
		}
	}

	// 3. EDNS(0): advertise 1232 bytes and require an OPT record back. Bigger
	//    advertised sizes are used by the tunnel, so this is not optional.
	ednsMsg := dnsx.BuildQuery(s.opts.Domain, dnsx.TypeA, 1232)
	ednsReply, err := srv.Query(probeCtx, ednsMsg)
	if err == nil {
		if m, perr := dnsx.Parse(ednsReply); perr == nil {
			res.Checks.EDNS = m.EDNS || m.EDNSUDPSize >= 512
			res.EDNS = res.Checks.EDNS
		}
	}

	// 4. No NXDOMAIN hijacking: a random name must come back NXDOMAIN. A
	//    resolver that answers with an address breaks tunnel framing.
	hijackMsg := dnsx.BuildQuery(dnsx.Name(s.opts.Domain), dnsx.TypeA, 0)
	if hijackReply, err := srv.Query(probeCtx, hijackMsg); err == nil {
		if m, perr := dnsx.Parse(hijackReply); perr == nil {
			res.Checks.NoHijack = m.RCode == dnsx.RCodeNXDomain
		}
	}

	// 5. Large TXT answers: query a long name and confirm the reply is not
	//    truncated, which is the shape tunnel packets take.
	bigMsg := dnsx.BuildQuery(longName(s.opts.Domain), dnsx.TypeTXT, 4096)
	if bigReply, err := srv.Query(probeCtx, bigMsg); err == nil {
		if m, perr := dnsx.Parse(bigReply); perr == nil {
			res.Checks.LargeReply = !m.Truncated
			if res.ReplyBytes < len(bigReply) {
				res.ReplyBytes = len(bigReply)
			}
		}
	}

	// 6. Fast enough to be useful.
	res.Checks.Fast = res.LatencyMs > 0 && res.LatencyMs < s.opts.FastLatencyMs

	res.Score = res.Checks.Passed()
	return res
}

// longName prefixes the tunnel domain with four 12-character labels, which makes
// the query large enough to expose truncation behaviour without ever leaving the
// tunnel's own zone.
func longName(domain string) string {
	var b strings.Builder
	for i := 0; i < 4; i++ {
		label := "pad" + string(rune('A'+i))
		label += strings.Repeat("x", 12-len(label))
		b.WriteString(label)
		b.WriteByte('.')
	}
	b.WriteString(strings.TrimSuffix(domain, "."))
	return b.String()
}

// Sort orders results by score (desc), then E2E success, then latency.
func Sort(rs []Result) {
	sort.SliceStable(rs, func(i, j int) bool {
		if rs[i].Score != rs[j].Score {
			return rs[i].Score > rs[j].Score
		}
		if rs[i].E2E != rs[j].E2E {
			return rs[i].E2E
		}
		return rs[i].LatencyMs < rs[j].LatencyMs
	})
}

// SortBy orders the results the way the table shows them.
//
// "score" is the default order, "latency" puts the quickest first,
// "resolver" is alphabetical and "e2e" puts the ones that carried a tunnel
// first.
func SortBy(rs []Result, by string) {
	switch by {
	case "latency":
		sort.SliceStable(rs, func(i, j int) bool { return rs[i].LatencyMs < rs[j].LatencyMs })
	case "resolver":
		sort.SliceStable(rs, func(i, j int) bool { return rs[i].Resolver < rs[j].Resolver })
	case "e2e":
		sort.SliceStable(rs, func(i, j int) bool {
			if rs[i].E2E != rs[j].E2E {
				return rs[i].E2E
			}
			if rs[i].Score != rs[j].Score {
				return rs[i].Score > rs[j].Score
			}
			return rs[i].LatencyMs < rs[j].LatencyMs
		})
	default:
		Sort(rs)
	}
}

// Filter keeps the results whose resolver matches the search text and whose
// score reaches the minimum.
//
// An empty search and a minimum of zero keep everything, which is what the
// table shows before anything is chosen.
func Filter(rs []Result, search string, minScore int) []Result {
	needle := strings.ToLower(strings.TrimSpace(search))
	out := make([]Result, 0, len(rs))
	for _, r := range rs {
		if r.Score < minScore {
			continue
		}
		if needle != "" && !strings.Contains(strings.ToLower(r.Resolver), needle) {
			continue
		}
		out = append(out, r)
	}
	return out
}

// TransportCounts says how many resolvers answered over UDP and over TCP.
//
// It is what tells the two cases apart: resolvers that are dead answer over
// neither, and a network that blocks DNS over TCP answers over UDP only.
func TransportCounts(rs []Result) (udp, tcp int) {
	for _, r := range rs {
		if r.UDP {
			udp++
		}
		if r.TCP {
			tcp++
		}
	}
	return udp, tcp
}

// BuiltIn returns the embedded resolver list.
func BuiltIn() []string {
	seen := make(map[string]bool)
	var out []string
	for _, line := range strings.Split(string(builtInList), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		// The list is hand-maintained, so the same resolver can end up under two
		// headings; scanning it twice only wastes the worker's time.
		if seen[line] {
			continue
		}
		seen[line] = true
		out = append(out, line)
	}
	return out
}

// ParseList reads a pasted or imported resolver list (one per line, commas or
// spaces allowed, comments and duplicates dropped).
func ParseList(text string) []string {
	seen := map[string]bool{}
	var out []string
	// Line-oriented: everything from a "#" to the end of the line is a comment, so
	// the words of a comment cannot be mistaken for resolvers the way splitting the
	// whole document on whitespace would do.
	for _, line := range strings.Split(text, "\n") {
		if i := strings.IndexByte(line, '#'); i >= 0 {
			line = line[:i]
		}
		fields := strings.FieldsFunc(line, func(r rune) bool {
			return r == ',' || r == ' ' || r == '\t' || r == ';'
		})
		for _, f := range fields {
			f = strings.TrimSpace(f)
			if f == "" || seen[f] {
				continue
			}
			seen[f] = true
			out = append(out, f)
		}
	}
	return out
}
