package scanner

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zodiacse7en/slipnet-desktop/internal/logx"
	"github.com/zodiacse7en/slipnet-desktop/internal/model"
	"github.com/zodiacse7en/slipnet-desktop/internal/tunnel"
)

// DefaultProbeURL is the end-to-end target. It answers 204 with no body, which
// keeps the test cheap while still proving a real outbound TCP path.
const DefaultProbeURL = "https://www.google.com/generate_204"

// E2EOptions describes an end-to-end tunnel test run.
type E2EOptions struct {
	// Profile is the template copied for each resolver. Only the resolver list
	// is replaced, so the wire format, keys and SSH settings stay identical.
	Profile *model.Profile
	// Resolvers are the candidate IPs to test.
	Resolvers []string
	// ProbeURL overrides DefaultProbeURL.
	ProbeURL string
	// Timeout bounds one tunnel build plus one HTTP request.
	Timeout time.Duration
	// Concurrency is how many tunnels run at once (default 6).
	Concurrency int
	// ScoreThreshold skips resolvers below this DNS score (default 4).
	ScoreThreshold int
	Log            *logx.Logger
}

// E2EOutcome is the result of one end-to-end test.
type E2EOutcome struct {
	Resolver  string
	OK        bool
	LatencyMs int
	Bytes     int
	Detail    string
}

// RunE2E builds a real tunnel per resolver and makes one HTTPS request through
// it. onResult fires as each resolver finishes.
func RunE2E(ctx context.Context, o E2EOptions, onResult func(E2EOutcome)) []E2EOutcome {
	if o.Profile == nil {
		return nil
	}
	if o.Concurrency <= 0 {
		o.Concurrency = 6
	}
	if o.Timeout <= 0 {
		o.Timeout = 25 * time.Second
	}
	if o.ProbeURL == "" {
		o.ProbeURL = DefaultProbeURL
	}
	var (
		mu    sync.Mutex
		out   []E2EOutcome
		sem   = make(chan struct{}, o.Concurrency)
		wg    sync.WaitGroup
	)
	for _, r := range o.Resolvers {
		r = normalizeResolver(r)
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
			res := runOne(ctx, o, resolver)
			if o.Log != nil {
				if res.OK {
					o.Log.Infof("E2E %-22s ok  %4dms %s", resolver, res.LatencyMs, res.Detail)
				} else {
					o.Log.Warnf("E2E %-22s FAILED %s", resolver, res.Detail)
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
	return out
}

// normalizeResolver turns one resolver entry into an address the tunnel can
// use.
//
// The entries reach this point in several shapes: what a person typed
// ("8.8.8.8"), what a profile holds ("8.8.8.8:53:0", with the authoritative
// flag) and the bare IPv6 form. The old version split on the colons and built
// "8.8.8.8:53:0:53" out of the second one, so every end-to-end test failed on
// a resolver that was perfectly fine.
func normalizeResolver(s string) string {
	s = trim(s)
	if s == "" {
		return ""
	}
	return resolverAddr(s, "53")
}

func trim(s string) string {
	start, end := 0, len(s)
	for start < end && (s[start] == ' ' || s[start] == '\t' || s[start] == '\n' || s[start] == '\r') {
		start++
	}
	for end > start && (s[end-1] == ' ' || s[end-1] == '\t' || s[end-1] == '\n' || s[end-1] == '\r') {
		end--
	}
	return s[start:end]
}

func runOne(ctx context.Context, o E2EOptions, resolver string) E2EOutcome {
	host, _, err := net.SplitHostPort(resolver)
	if err != nil {
		host = resolver
	}
	res := E2EOutcome{Resolver: host}

	clone := o.Profile.Clone()
	clone.Resolvers = []model.Resolver{parseOneResolver(resolver)}
	clone.ListenPort = 0
	clone.ListenHost = "127.0.0.1"

	testCtx, cancel := context.WithTimeout(ctx, o.Timeout)
	defer cancel()

	bus := logx.NewBus(24)
	exit, err := tunnel.Build(clone, tunnel.Config{
		Log:  bus.Logger("e2e:" + host),
		Up:   new(atomic.Int64),
		Down: new(atomic.Int64),
	})
	if err != nil {
		res.Detail = fmt.Sprintf("tunnel: %v", err)
		return res
	}
	defer exit.Close()

	start := time.Now()
	n, status, err := httpProbe(testCtx, o.Timeout, exit.DialContext, o.ProbeURL)
	res.LatencyMs = int(time.Since(start) / time.Millisecond)
	res.Bytes = n
	if err != nil {
		res.Detail = err.Error()
		return res
	}
	res.OK = true
	res.Detail = fmt.Sprintf("HTTP %d, %d bytes", status, n)
	return res
}

func parseOneResolver(addr string) model.Resolver {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		host, port = addr, "53"
	}
	p := 53
	if v, err := fmt.Sscanf(port, "%d", &p); err != nil || v != 1 {
		p = 53
	}
	return model.Resolver{Host: host, Port: p}
}

// httpProbe performs a GET through the exit and reports the body size.
func httpProbe(ctx context.Context, timeout time.Duration, dial func(context.Context, string, string) (net.Conn, error), url string) (int, int, error) {
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	client := &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			DialContext: dial,
			TLSClientConfig: &tls.Config{
				MinVersion: tls.VersionTLS12,
			},
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, 0, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0 Safari/537.36")
	resp, err := client.Do(req)
	if err != nil {
		return 0, 0, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil && len(body) == 0 {
		return 0, resp.StatusCode, err
	}
	return len(body), resp.StatusCode, nil
}
