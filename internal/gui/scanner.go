package gui

import (
	"context"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/zodiacse7en/slipnet-desktop/internal/logx"
	"github.com/zodiacse7en/slipnet-desktop/internal/model"
	"github.com/zodiacse7en/slipnet-desktop/internal/scanner"
)

// scannerPage discovers DNS resolvers that can carry the tunnel, optionally
// following up with a real end-to-end test through each candidate.
type scannerPage struct {
	app *App
	pal Palette

	root fyne.CanvasObject

	profileSel *widget.Select
	domain     *widget.Entry
	transport  *widget.Select
	dohURL     *widget.Entry
	resolverTx *widget.Entry
	poolTx     *widget.Entry
	concurrency *widget.Entry
	e2eCheck   *widget.Check

	startBtn *widget.Button
	stopBtn  *widget.Button
	progress *widget.ProgressBar
	statusTx *canvas.Text

	table *widget.Table
	mu    sync.Mutex
	rows  []scanner.Result
	marks map[string]scanner.E2EOutcome
	// dirty marks the table as needing a repaint. A scan produces a result
	// every few milliseconds and each one used to trigger a full table
	// relayout, which kept the interface busy repainting instead of scanning.
	dirty atomic.Bool

	cancel context.CancelFunc
	running bool
}

var scanColumns = []string{"Resolver", "Score", "Latency", "Checks", "E2E", "Detail"}

func newScannerPage(a *App) *scannerPage {
	pal := a.palette()
	s := &scannerPage{app: a, pal: pal, marks: map[string]scanner.E2EOutcome{}}

	profiles := a.store.Profiles()
	names := make([]string, 0, len(profiles))
	for _, p := range profiles {
		names = append(names, p.Name)
	}
	// The widgets are built first: Select.SetSelected runs its OnChanged
	// callback, so the fields it fills must already exist.
	s.domain = widget.NewEntry()
	s.domain.SetPlaceHolder("t.example.com")

	s.transport = widget.NewSelect([]string{"UDP", "TCP", "DOT", "DOH"}, nil)
	s.transport.SetSelected("UDP")
	s.dohURL = widget.NewEntry()
	s.dohURL.SetPlaceHolder("https://dns.google/dns-query")

	s.resolverTx = widget.NewMultiLineEntry()
	s.resolverTx.SetMinRowsVisible(4)
	s.resolverTx.SetText(strings.Join(scanner.BuiltIn()[:40], "\n"))
	s.resolverTx.SetPlaceHolder("8.8.8.8\n1.1.1.1:53")

	s.profileSel = widget.NewSelect(names, func(name string) {
		p, err := a.store.ProfileByName(name)
		if err != nil || p == nil {
			return
		}
		s.domain.SetText(p.Domain)
		s.dohURL.SetText(p.DoHURL)
		s.resolverTx.SetText(model.DisplayResolvers(p.Resolvers))
		if p.DNSTransport != "" {
			s.transport.SetSelected(strings.ToUpper(p.DNSTransport))
		}
	})
	if len(names) > 0 {
		seed := names[0]
		if act := a.store.ActiveProfile(); act != nil {
			for _, n := range names {
				if n == act.Name {
					seed = n
					break
				}
			}
		}
		s.profileSel.SetSelected(seed)
	}

	s.concurrency = widget.NewEntry()
	s.concurrency.SetText("16")
	s.e2eCheck = widget.NewCheck(tr("scanner.e2e"), nil)

	s.startBtn = widget.NewButtonWithIcon(tr("scanner.start"), theme.MediaPlayIcon(), s.start)
	s.startBtn.Importance = widget.HighImportance
	s.stopBtn = widget.NewButtonWithIcon(tr("scanner.stop"), theme.MediaStopIcon(), s.stop)
	s.stopBtn.Importance = widget.DangerImportance
	s.stopBtn.Disable()

	s.progress = widget.NewProgressBar()
	s.progress.Hide()
	s.statusTx = subtitle(pal, tr("scanner.none"))

	options := newPanel(pal, container.NewVBox(
		sectionTitle(pal, tr("scanner.title")),
		fieldRow(pal, tr("nav.profiles"), s.profileSel),
		fieldRow(pal, tr("scanner.domain"), s.domain),
		fieldRow(pal, tr("scanner.transport"), s.transport),
		fieldRow(pal, "DoH URL", s.dohURL),
		fieldRow(pal, tr("scanner.concurrency"), s.concurrency),
		container.NewPadded(s.e2eCheck),
		fieldRow(pal, tr("scanner.resolvers"), boundedBox(s.resolverTx, fyne.NewSize(420, 96))),
		helpLine(pal, tr("scanner.resolvers_help")),
		container.NewHBox(
			widget.NewButtonWithIcon(tr("scanner.builtin"), theme.ViewRefreshIcon(), func() {
				s.resolverTx.SetText(strings.Join(scanner.BuiltIn(), "\n"))
			}),
			widget.NewButtonWithIcon(tr("scanner.file"), theme.FolderOpenIcon(), s.loadFile),
			widget.NewButtonWithIcon(tr("common.copy"), theme.ContentCopyIcon(), func() {
				a.clipboardCopy(s.csv())
			}),
			widget.NewButtonWithIcon(tr("scanner.apply"), theme.ConfirmIcon(), s.applyBest),
		),
	))

	header := container.NewBorder(nil, nil,
		container.NewVBox(heading(pal, tr("scanner.title")), s.statusTx),
		container.NewHBox(container.NewPadded(s.startBtn), container.NewPadded(s.stopBtn)),
		nil)

	s.table = widget.NewTable(
		func() (int, int) {
			s.mu.Lock()
			defer s.mu.Unlock()
			return len(s.rows), len(scanColumns)
		},
		func() fyne.CanvasObject {
			t := canvas.NewText("", pal.Text)
			t.TextSize = 13
			return t
		},
		func(id widget.TableCellID, obj fyne.CanvasObject) {
			s.mu.Lock()
			defer s.mu.Unlock()
			t, ok := obj.(*canvas.Text)
			if !ok || id.Row >= len(s.rows) || id.Col >= len(scanColumns) {
				return
			}
			row := s.rows[id.Row]
			texts := []string{
				row.Resolver,
				strconv.Itoa(row.Score) + "/6",
				strconv.Itoa(row.LatencyMs) + " ms",
				row.Checks.Tags(),
				e2eLabel(row, s.marks[row.Resolver]),
				orDash(row.Error),
			}
			t.Text = texts[id.Col]
			switch {
			case id.Col == 1 && row.Score >= 5:
				t.Color = pal.Connected
			case id.Col == 1 && row.Score <= 2:
				t.Color = pal.Disconnected
			case id.Col == 4 && row.E2E:
				t.Color = pal.Connected
			default:
				t.Color = pal.Text
			}
			t.Refresh()
		},
	)
	s.table.SetColumnWidth(0, 160)
	s.table.SetColumnWidth(1, 60)
	s.table.SetColumnWidth(2, 80)
	s.table.SetColumnWidth(3, 240)
	s.table.SetColumnWidth(4, 100)
	s.table.SetColumnWidth(5, 200)

	// The pool is the client-wide resolver list. The dnstt.xyz app keeps a similar
	// "DNS server list" with latency results attached, because the people who need
	// a desktop tunnel client are the same people re-entering the same working
	// resolvers into every profile by hand.
	s.poolTx = widget.NewMultiLineEntry()
	s.poolTx.SetMinRowsVisible(4)
	s.poolTx.SetText(strings.Join(s.poolLines(), "\n"))
	poolPanel := newPanel(pal, container.NewVBox(
		sectionTitle(pal, tr("scanner.pool")),
		boundedBox(s.poolTx, fyne.NewSize(560, 90)),
		helpLine(pal, tr("scanner.pool_help")),
		container.NewHBox(
			widget.NewButtonWithIcon(tr("scanner.pool_save"), theme.DocumentSaveIcon(), s.savePool),
			widget.NewButtonWithIcon(tr("scanner.pool_use"), theme.ListIcon(), s.poolToList),
			widget.NewButtonWithIcon(tr("scanner.pool_best"), theme.ContentAddIcon(), s.bestToPool),
		),
	))

	results := newPanel(pal, container.NewVBox(
		sectionTitle(pal, tr("scanner.results")),
		boundedBox(s.table, fyne.NewSize(560, 240)),
	))

	s.root = container.NewBorder(header, container.NewPadded(s.progress), nil, nil,
		container.NewVScroll(container.NewPadded(container.NewVBox(options, poolPanel, results))))
	return s
}

func (s *scannerPage) container() fyne.CanvasObject { return s.root }

// setProfile preselects a profile when jumping in from the profile list.
func (s *scannerPage) setProfile(id string) {
	p, err := s.app.store.Profile(id)
	if err != nil {
		return
	}
	s.profileSel.SetSelected(p.Name)
	s.domain.SetText(p.Domain)
	s.dohURL.SetText(p.DoHURL)
	s.resolverTx.SetText(model.DisplayResolvers(p.Resolvers))
	if p.DNSTransport != "" {
		s.transport.SetSelected(strings.ToUpper(p.DNSTransport))
	}
}

func (s *scannerPage) loadFile() {
	dialog.ShowFileOpen(func(rc fyne.URIReadCloser, err error) {
		if err != nil || rc == nil {
			return
		}
		defer rc.Close()
		raw, err := io.ReadAll(rc)
		if err != nil || len(raw) == 0 {
			return
		}
		s.resolverTx.SetText(strings.TrimSpace(string(raw)))
	}, s.app.win)
}

// start launches the scan in the background.
func (s *scannerPage) start() {
	if s.running {
		return
	}
	domain := strings.TrimSpace(s.domain.Text)
	if domain == "" {
		s.app.errorDialog(fmt.Errorf("a tunnel domain is required (for example t.example.com)"))
		return
	}
	resolvers := scanner.ParseList(s.resolverTx.Text)
	if len(resolvers) == 0 {
		s.app.errorDialog(fmt.Errorf("no resolvers to test"))
		return
	}
	concurrency, _ := strconv.Atoi(strings.TrimSpace(s.concurrency.Text))
	transport := strings.ToLower(strings.TrimSpace(s.transport.Selected))
	if transport == "" {
		transport = "udp"
	}

	s.mu.Lock()
	s.rows = nil
	s.marks = map[string]scanner.E2EOutcome{}
	s.mu.Unlock()
	s.table.Refresh()

	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	s.setRunning(true)
	s.progress.SetValue(0)
	s.progress.Show()
	s.statusTx.Text = fmt.Sprintf("%s %d…", tr("scanner.running"), len(resolvers))
	s.statusTx.Refresh()

	opts := scanner.Options{
		Domain:      domain,
		Resolvers:   resolvers,
		Transport:   transport,
		DoHURL:      strings.TrimSpace(s.dohURL.Text),
		Concurrency: concurrency,
		Timeout:     4 * time.Second,
	}
	started := time.Now()

	// The table is repainted on a timer rather than once per result. A scan
	// hands over a result every few milliseconds and a full table relayout for
	// each of them is what made the interface crawl while a scan ran.
	stopPainter := make(chan struct{})
	var painter sync.WaitGroup
	painter.Add(1)
	go func() {
		defer painter.Done()
		ticker := time.NewTicker(150 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stopPainter:
				return
			case <-ticker.C:
			}
			if !s.dirty.Swap(false) {
				continue
			}
			fyne.Do(func() {
				s.progress.SetValue(float64(len(s.snapshot())) / float64(len(resolvers)))
				s.table.Refresh()
			})
		}
	}()

	go func() {
		defer func() {
			close(stopPainter)
			painter.Wait()
			fyne.Do(func() {
				s.setRunning(false)
				s.progress.Hide()
				s.statusTx.Text = fmt.Sprintf("%s — %d %s", tr("scanner.done"), len(s.snapshot()), tr("scanner.results"))
				s.statusTx.Refresh()
				s.table.Refresh()
				s.app.bus.Logf(logx.LevelInfo, "scanner", "scan finished in %s", time.Since(started).Round(time.Second))
			})
		}()

		sc := scanner.New(opts, s.app.bus.Logger("scanner"))
		results := sc.Run(ctx, func(r scanner.Result) {
			s.mu.Lock()
			s.rows = append(s.rows, r)
			s.mu.Unlock()
			s.dirty.Store(true)
		})
		if ctx.Err() != nil {
			return
		}
		if !s.e2eCheck.Checked {
			return
		}
		prof, _ := s.app.store.ProfileByName(s.profileSel.Selected)
		if prof == nil {
			prof = model.NewProfile(model.TunnelDNSTT)
			prof.Domain = domain
		}
		good := candidates(results, s.e2eCheck.Checked)
		if len(good) == 0 {
			return
		}
		fyne.Do(func() {
			s.statusTx.Text = fmt.Sprintf("E2E: %d %s…", len(good), "resolvers")
			s.statusTx.Refresh()
		})
		outcomes := scanner.RunE2E(ctx, scanner.E2EOptions{
			Profile:     prof,
			Resolvers:   good,
			Concurrency: 4,
			Timeout:     25 * time.Second,
			Log:         s.app.bus.Logger("e2e"),
		}, func(o scanner.E2EOutcome) {
			s.mu.Lock()
			s.marks[o.Resolver] = o
			for i := range s.rows {
				if sameHost(s.rows[i].Resolver, o.Resolver) {
					s.rows[i].E2E = o.OK
					s.rows[i].E2ELatency = o.LatencyMs
					s.rows[i].E2EDetail = o.Detail
				}
			}
			s.mu.Unlock()
			fyne.Do(func() { s.table.Refresh() })
		})
		_ = outcomes
		sort.SliceStable(results, func(i, j int) bool { return better(results[i], results[j]) })
		fyne.Do(func() { s.table.Refresh() })
	}()
}

// stop cancels a running scan.
func (s *scannerPage) stop() {
	if s.cancel != nil {
		s.cancel()
	}
}

func (s *scannerPage) setRunning(on bool) {
	s.running = on
	if on {
		s.startBtn.Disable()
		s.stopBtn.Enable()
	} else {
		s.startBtn.Enable()
		s.stopBtn.Disable()
	}
}

func (s *scannerPage) snapshot() []scanner.Result {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]scanner.Result(nil), s.rows...)
}

// displayLines renders resolvers one per line, the way the pool box is written.
func displayLines(rs []model.Resolver) []string {
	out := make([]string, 0, len(rs))
	for _, r := range rs {
		if s := r.Display(); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// poolLines returns the stored pool, falling back to the built-in list the first
// time so the box is never empty for no reason.
func (s *scannerPage) poolLines() []string {
	if st := s.app.store.Settings(); len(st.ResolverPool) > 0 {
		// Shown the way a person writes them. A pool saved by an older build
		// still carries the ":53:0" tail on every entry, and that is what made
		// the list look broken.
		if lines := displayLines(model.ParseResolverList(strings.Join(st.ResolverPool, "\n"))); len(lines) > 0 {
			return lines
		}
	}
	return scanner.BuiltIn()
}

// savePool writes the pool box back to the settings. Blank and commented lines are
// dropped, and duplicates are removed, so the list stays usable as a scan target.
func (s *scannerPage) savePool() {
	lines := scanner.ParseList(s.poolTx.Text)
	if len(lines) == 0 {
		s.app.errorDialog(fmt.Errorf("the pool is empty"))
		return
	}
	// Stored the way a person writes them: "8.8.8.8", "8.8.8.8:5353",
	// "[2001:db8::1]". The canonical wire form ends every entry in ":53:0",
	// which says nothing, and the brackets are what keep an IPv6 address from
	// swallowing the entry after it.
	rs := model.ParseResolverList(strings.Join(lines, "\n"))
	if len(rs) == 0 {
		s.app.errorDialog(fmt.Errorf("none of those lines name a resolver"))
		return
	}
	canonical := displayLines(rs)
	st := s.app.store.Settings()
	st.ResolverPool = canonical
	s.app.store.SetSettings(st)
	lines = canonical
	s.poolTx.SetText(strings.Join(lines, "\n"))
	s.app.bus.Logf(logx.LevelInfo, "scanner", "resolver pool saved with %d entries", len(lines))
	s.app.infoDialog(tr("scanner.pool_save"), fmt.Sprintf("%d resolvers in the pool.", len(lines)))
}

// poolToList copies the pool into the scan list, which is what a rescan after
// editing the pool needs.
func (s *scannerPage) poolToList() {
	lines := scanner.ParseList(s.poolTx.Text)
	if len(lines) == 0 {
		s.app.errorDialog(fmt.Errorf("the pool is empty"))
		return
	}
	s.resolverTx.SetText(strings.Join(lines, "\n"))
	s.app.bus.Logf(logx.LevelInfo, "scanner", "loaded %d resolvers from the pool", len(lines))
}

// bestToPool keeps the winners of a scan: the pool is where good resolvers
// accumulate, and profiles pull from it rather than each storing a copy.
func (s *scannerPage) bestToPool() {
	rows := s.snapshot()
	if len(rows) == 0 {
		s.app.errorDialog(fmt.Errorf("nothing to add yet — run a scan first"))
		return
	}
	var best []string
	for _, r := range rows {
		if r.Score < 5 {
			continue
		}
		best = append(best, r.Resolver)
	}
	if len(best) == 0 {
		s.app.errorDialog(fmt.Errorf("no resolver scored 5/6 or better"))
		return
	}
	merged := scanner.ParseList(strings.Join(append(s.poolLines(), best...), "\n"))
	rs := model.ParseResolverList(strings.Join(merged, "\n"))
	if len(rs) == 0 {
		s.app.errorDialog(fmt.Errorf("none of those lines name a resolver"))
		return
	}
	canonical := displayLines(rs)
	st := s.app.store.Settings()
	st.ResolverPool = canonical
	s.app.store.SetSettings(st)
	s.poolTx.SetText(strings.Join(canonical, "\n"))
	s.app.bus.Logf(logx.LevelInfo, "scanner", "pool now holds %d resolvers", len(merged))
}

// applyBest writes the strongest resolvers back into the selected profile.
func (s *scannerPage) applyBest() {
	rows := s.snapshot()
	if len(rows) == 0 {
		s.app.errorDialog(fmt.Errorf("nothing to apply yet — run a scan first"))
		return
	}
	name := s.profileSel.Selected
	p, err := s.app.store.ProfileByName(name)
	if err != nil || p == nil {
		s.app.errorDialog(fmt.Errorf("choose the profile to update"))
		return
	}
	n := 0
	var rs []model.Resolver
	for _, r := range rows {
		if r.Score < 5 {
			continue
		}
		// Parse rather than splitting on ":" — an IPv6 resolver is full of colons
		// and the naive cut turned "2001:4860::8888" into host "2001".
		for _, one := range model.ParseResolvers(r.Resolver) {
			rs = append(rs, one)
			n++
			break
		}
		if n >= 8 {
			break
		}
	}
	if len(rs) == 0 {
		s.app.errorDialog(fmt.Errorf("no resolver scored 5/6 or better"))
		return
	}
	p.Resolvers = rs
	if err := s.app.store.SaveProfile(p); err != nil {
		s.app.errorDialog(err)
		return
	}
	s.app.bus.Logf(logx.LevelInfo, "scanner", "applied %d resolvers to %q", len(rs), p.Name)
	s.app.infoDialog(tr("scanner.apply"), fmt.Sprintf("%d resolvers saved to %q.", len(rs), p.Name))
}

// csv renders the results as CSV so they can be pasted into a file.
func (s *scannerPage) csv() string {
	rows := s.snapshot()
	var b strings.Builder
	b.WriteString("resolver,score,latency_ms,checks,e2e,detail\n")
	for _, r := range rows {
		b.WriteString(fmt.Sprintf("%s,%d,%d,\"%s\",%s,\"%s\"\n",
			r.Resolver, r.Score, r.LatencyMs, r.Checks.Tags(), yesNo(r.E2E), strings.ReplaceAll(r.E2EDetail, "\"", "'")))
	}
	return b.String()
}

func candidates(rows []scanner.Result, e2e bool) []string {
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		if r.Error != "" {
			continue
		}
		if !e2e && r.Score < 4 {
			continue
		}
		if r.Score < 3 {
			continue
		}
		// The host is taken with the resolver parser rather than by cutting
		// at the first colon: an IPv6 resolver is nothing but colons, and the
		// cut turned "2001:4860::8888" into "2001".
		entry, _ := model.ParseResolverEntry(r.Resolver)
		if entry.Host == "" {
			continue
		}
		out = append(out, entry.Host)
		if len(out) >= 24 {
			break
		}
	}
	return out
}

func better(a, b scanner.Result) bool {
	if a.E2E != b.E2E {
		return a.E2E
	}
	if a.Score != b.Score {
		return a.Score > b.Score
	}
	return a.LatencyMs < b.LatencyMs
}

func sameHost(a, b string) bool {
	ea, _ := model.ParseResolverEntry(a)
	eb, _ := model.ParseResolverEntry(b)
	return ea.Host == eb.Host
}

func e2eLabel(r scanner.Result, mark scanner.E2EOutcome) string {
	if !r.E2E && mark.Resolver == "" {
		return "—"
	}
	if r.E2E {
		return fmt.Sprintf("ok %dms", r.E2ELatency)
	}
	return "fail"
}

func yesNo(v bool) string {
	if v {
		return "yes"
	}
	return "no"
}
