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

	profileSel  *widget.Select
	domain      *widget.Entry
	transport   *widget.Select
	dohURL      *widget.Entry
	dohRow      *fyne.Container
	resolverTx  *widget.Entry
	poolTx      *widget.Entry
	concurrency *widget.Entry
	e2eCheck    *widget.Check

	sortSel  *widget.Select
	filterTx *widget.Entry
	scoreSel *widget.Select
	selCount *canvas.Text

	startBtn *widget.Button
	stopBtn  *widget.Button
	progress *widget.ProgressBar
	statusTx *canvas.Text

	table *widget.Table
	mu    sync.Mutex
	rows  []scanner.Result
	// view is what the table shows: the rows that pass the filter, in the
	// chosen order.
	view []scanner.Result
	// selected holds the resolvers the user ticked.
	selected map[string]bool
	marks    map[string]scanner.E2EOutcome
	// dirty marks the table as needing a repaint. A scan produces a result
	// every few milliseconds and each one used to trigger a full table
	// relayout, which kept the interface busy repainting instead of scanning.
	dirty atomic.Bool

	cancel  context.CancelFunc
	running bool
}

var scanColumns = []string{"", "Resolver", "Score", "Latency", "Checks", "Transport", "E2E", "Detail"}

func newScannerPage(a *App) *scannerPage {
	pal := a.palette()
	s := &scannerPage{app: a, pal: pal, marks: map[string]scanner.E2EOutcome{}, selected: map[string]bool{}}

	profiles := a.store.Profiles()
	names := make([]string, 0, len(profiles))
	for _, p := range profiles {
		names = append(names, p.Name)
	}
	// The widgets are built first: Select.SetSelected runs its OnChanged
	// callback, so the fields it fills must already exist.
	s.domain = widget.NewEntry()
	s.domain.SetPlaceHolder("t.example.com")

	s.transport = widget.NewSelect([]string{"UDP", "TCP", "DOT", "DOH", "BOTH"}, func(string) {
		s.updateTransportFields()
	})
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
		s.updateTransportFields()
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

	// The results can be put in order and narrowed down, and the rows can be
	// ticked to pick the good ones.
	//
	// The three controls are made before any of them is given its value:
	// giving a select its value fires its callback, and the callback reads
	// the other two. A select that was given its value while its neighbour
	// was still missing took the whole window down.
	s.sortSel = widget.NewSelect([]string{"Score", "Latency", "Resolver", "E2E"}, func(string) {
		s.rebuildView()
	})
	s.filterTx = widget.NewEntry()
	s.filterTx.SetPlaceHolder("8.8.")
	s.filterTx.OnChanged = func(string) { s.rebuildView() }
	s.scoreSel = widget.NewSelect([]string{"All", "1+", "2+", "3+", "4+", "5+", "6/6"}, func(string) {
		s.rebuildView()
	})
	s.selCount = subtitle(pal, "")

	s.startBtn = widget.NewButtonWithIcon(tr("scanner.start"), theme.MediaPlayIcon(), s.start)
	s.startBtn.Importance = widget.HighImportance
	s.stopBtn = widget.NewButtonWithIcon(tr("scanner.stop"), theme.MediaStopIcon(), s.stop)
	s.stopBtn.Importance = widget.DangerImportance
	s.stopBtn.Disable()

	s.progress = widget.NewProgressBar()
	s.progress.Hide()
	s.statusTx = subtitle(pal, tr("scanner.none"))

	s.dohRow = fieldRow(pal, "DoH URL", s.dohURL)

	options := newPanel(pal, container.NewVBox(
		sectionTitle(pal, tr("scanner.title")),
		fieldRow(pal, tr("nav.profiles"), s.profileSel),
		fieldRow(pal, tr("scanner.domain"), s.domain),
		fieldRow(pal, tr("scanner.transport"), s.transport),
		s.dohRow,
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
			return len(s.view), len(scanColumns)
		},
		func() fyne.CanvasObject {
			t := canvas.NewText("", pal.Text)
			t.TextSize = 13
			return t
		},
		func(id widget.TableCellID, obj fyne.CanvasObject) {
			// Everything the cell needs is read under the lock: the rows are
			// filled in by the scan and the marks by the end-to-end test.
			s.mu.Lock()
			if id.Row >= len(s.view) || id.Col >= len(scanColumns) {
				s.mu.Unlock()
				return
			}
			row := s.view[id.Row]
			mark := s.marks[row.Resolver]
			picked := s.selected[row.Resolver]
			s.mu.Unlock()

			if id.Col == 0 {
				c, ok := obj.(*widget.Check)
				if !ok {
					return
				}
				// The value is set directly: SetChecked would call the
				// callback and mark the row as picked by the reader.
				c.Checked = picked
				c.OnChanged = func(on bool) {
					s.mu.Lock()
					if on {
						s.selected[row.Resolver] = true
					} else {
						delete(s.selected, row.Resolver)
					}
					s.mu.Unlock()
					s.updateSelectionCount()
				}
				c.Refresh()
				return
			}
			t, ok := obj.(*canvas.Text)
			if !ok {
				return
			}
			texts := []string{
				"",
				row.Resolver,
				strconv.Itoa(row.Score) + "/6",
				strconv.Itoa(row.LatencyMs) + " ms",
				row.Checks.Tags(),
				row.Transports(),
				e2eLabel(row, mark),
				orDash(row.Error),
			}
			t.Text = texts[id.Col]
			switch {
			case id.Col == 2 && row.Score >= 5:
				t.Color = pal.Connected
			case id.Col == 2 && row.Score <= 2:
				t.Color = pal.Disconnected
			case id.Col == 6 && row.E2E:
				t.Color = pal.Connected
			default:
				t.Color = pal.Text
			}
			t.Refresh()
		},
	)
	s.table.CreateHeader = func() fyne.CanvasObject {
		t := canvas.NewText("", pal.TextMuted)
		t.TextSize = 12
		t.TextStyle = fyne.TextStyle{Bold: true}
		return t
	}
	s.table.UpdateHeader = func(id widget.TableCellID, obj fyne.CanvasObject) {
		t, ok := obj.(*canvas.Text)
		if !ok || id.Col >= len(scanColumns) {
			return
		}
		t.Text = scanColumns[id.Col]
		t.Refresh()
	}
	s.table.SetColumnWidth(0, 36)
	s.table.SetColumnWidth(1, 160)
	s.table.SetColumnWidth(2, 60)
	s.table.SetColumnWidth(3, 80)
	s.table.SetColumnWidth(4, 240)
	s.table.SetColumnWidth(5, 90)
	s.table.SetColumnWidth(6, 100)
	s.table.SetColumnWidth(7, 200)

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
		container.NewHBox(
			compactRow(tr("scanner.sort"), s.sortSel),
			compactRow(tr("scanner.filter"), s.filterTx),
			compactRow(tr("scanner.score"), s.scoreSel),
		),
		container.NewHBox(
			s.selCount,
			widget.NewButtonWithIcon(tr("scanner.selected_pool"), theme.ContentAddIcon(), s.selectedToPool),
			widget.NewButtonWithIcon(tr("scanner.selected_profile"), theme.ConfirmIcon(), s.selectedToProfile),
		),
		boundedBox(s.table, fyne.NewSize(560, 240)),
	))

	s.root = container.NewBorder(header, container.NewPadded(s.progress), nil, nil,
		container.NewVScroll(container.NewPadded(container.NewVBox(options, poolPanel, results))))
	// The selects are given their values once everything they read exists.
	// Giving a select its value fires its callback, and the callback repaints
	// the table - which was not there yet while the page was being built.
	s.sortSel.SetSelected("Score")
	s.scoreSel.SetSelected("All")
	s.updateTransportFields()
	return s
}

func (s *scannerPage) container() fyne.CanvasObject { return s.root }

// updateTransportFields shows the DoH URL only when it means something.
func (s *scannerPage) updateTransportFields() {
	if s.dohRow == nil {
		return
	}
	if strings.EqualFold(s.transport.Selected, "DOH") {
		s.dohRow.Show()
	} else {
		s.dohRow.Hide()
	}
}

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
	s.updateTransportFields()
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
	s.view = nil
	s.marks = map[string]scanner.E2EOutcome{}
	s.selected = map[string]bool{}
	s.mu.Unlock()
	s.updateSelectionCount()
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
				s.rebuildView()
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
				s.rebuildView()
				s.noteTransportSupport()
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
			fyne.Do(func() { s.rebuildView() })
		})
		_ = outcomes
		sort.SliceStable(results, func(i, j int) bool { return better(results[i], results[j]) })
		fyne.Do(func() { s.rebuildView() })
	}()
}

// noteTransportSupport says when the network refused one of the transports.
//
// Every resolver failing the same way is the tell: a firewall that blocks
// DNS over TCP gives the same answer for every address, while dead
// resolvers fail in their own ways.
func (s *scannerPage) noteTransportSupport() {
	rows := s.snapshot()
	if len(rows) == 0 {
		return
	}
	udp, tcp := scanner.TransportCounts(rows)
	if udp > 0 && tcp == 0 {
		s.app.bus.Logf(logx.LevelWarn, "scanner",
			"no resolver answered over TCP; the network or a firewall blocks DNS over TCP")
		s.statusTx.Text = fmt.Sprintf("%s — %s", tr("scanner.done"), tr("scanner.no_tcp"))
		s.statusTx.Refresh()
	}
}

// rebuildView puts the rows in order and drops the ones the filter excludes.
func (s *scannerPage) rebuildView() {
	s.mu.Lock()
	rows := append([]scanner.Result(nil), s.rows...)
	s.mu.Unlock()

	view := scanner.Filter(rows, s.filterTx.Text, s.minScore())
	scanner.SortBy(view, s.sortValue())

	s.mu.Lock()
	s.view = view
	s.mu.Unlock()
	s.table.Refresh()
}

// minScore returns the score the filter asks for.
func (s *scannerPage) minScore() int {
	switch s.scoreSel.Selected {
	case "1+":
		return 1
	case "2+":
		return 2
	case "3+":
		return 3
	case "4+":
		return 4
	case "5+":
		return 5
	case "6/6":
		return 6
	default:
		return 0
	}
}

// sortValue returns the sort order the table uses.
func (s *scannerPage) sortValue() string {
	switch s.sortSel.Selected {
	case "Latency":
		return "latency"
	case "Resolver":
		return "resolver"
	case "E2E":
		return "e2e"
	default:
		return "score"
	}
}

// updateSelectionCount tells how many resolvers are ticked.
func (s *scannerPage) updateSelectionCount() {
	s.mu.Lock()
	n := len(s.selected)
	s.mu.Unlock()
	if n == 0 {
		s.selCount.Text = ""
	} else {
		s.selCount.Text = fmt.Sprintf("%d %s", n, tr("scanner.selected"))
	}
	s.selCount.Refresh()
}

// selectedResolvers returns the ticked resolvers.
func (s *scannerPage) selectedResolvers() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.selected))
	for r := range s.selected {
		out = append(out, r)
	}
	sort.Strings(out)
	return out
}

// selectedToPool puts the ticked resolvers into the pool.
func (s *scannerPage) selectedToPool() {
	picked := s.selectedResolvers()
	if len(picked) == 0 {
		s.app.errorDialog(fmt.Errorf("tick the resolvers you want first"))
		return
	}
	merged := scanner.ParseList(strings.Join(append(s.poolLines(), picked...), "\n"))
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
	s.app.bus.Logf(logx.LevelInfo, "scanner", "%d selected resolvers went into the pool", len(picked))
	s.app.infoDialog(tr("scanner.pool"), fmt.Sprintf("%d %s", len(picked), tr("scanner.selected")))
}

// selectedToProfile writes the ticked resolvers into the selected profile.
func (s *scannerPage) selectedToProfile() {
	picked := s.selectedResolvers()
	if len(picked) == 0 {
		s.app.errorDialog(fmt.Errorf("tick the resolvers you want first"))
		return
	}
	name := s.profileSel.Selected
	p, err := s.app.store.ProfileByName(name)
	if err != nil || p == nil {
		s.app.errorDialog(fmt.Errorf("choose the profile to update"))
		return
	}
	var rs []model.Resolver
	for _, one := range picked {
		for _, r := range model.ParseResolvers(one) {
			rs = append(rs, r)
			break
		}
	}
	if len(rs) == 0 {
		s.app.errorDialog(fmt.Errorf("none of the ticked rows name a resolver"))
		return
	}
	p.Resolvers = rs
	if err := s.app.store.SaveProfile(p); err != nil {
		s.app.errorDialog(err)
		return
	}
	s.app.bus.Logf(logx.LevelInfo, "scanner", "applied %d resolvers to %q", len(rs), p.Name)
	s.app.infoDialog(tr("scanner.apply"), fmt.Sprintf("%d %s %q", len(rs), tr("scanner.selected"), p.Name))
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
	b.WriteString("resolver,score,latency_ms,checks,transport,e2e,detail\n")
	for _, r := range rows {
		b.WriteString(fmt.Sprintf("%s,%d,%d,\"%s\",\"%s\",%s,\"%s\"\n",
			r.Resolver, r.Score, r.LatencyMs, r.Checks.Tags(), r.Transports(), yesNo(r.E2E),
			strings.ReplaceAll(r.E2EDetail, "\"", "'")))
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
