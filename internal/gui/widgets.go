package gui

import (
	"fmt"
	"image/color"
	"strings"
	"sync"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/widget"

	"github.com/zodiacse7en/slipnet-desktop/internal/engine"
)

// panel draws a rounded surface behind content: the desktop equivalent of the
// Material card used across the Android app.
type panel struct {
	widget.BaseWidget

	body    fyne.CanvasObject
	surface *canvas.Rectangle
	pad     float32
}

func newPanel(pal Palette, body fyne.CanvasObject) *panel {
	r := canvas.NewRectangle(pal.SurfaceRaised)
	r.CornerRadius = 14
	r.StrokeColor = pal.Border
	r.StrokeWidth = 1
	p := &panel{body: body, surface: r, pad: 14}
	p.ExtendBaseWidget(p)
	return p
}

// setSurface swaps the fill colour, used to tint a card when something is wrong.
func (p *panel) setSurface(c color.Color) {
	p.surface.FillColor = c
	p.surface.Refresh()
}

// MinSize includes the inner padding.
func (p *panel) MinSize() fyne.Size {
	return p.body.MinSize().Add(fyne.NewSize(p.pad*2, p.pad*2))
}

// CreateRenderer paints the surface and delegates layout to the body.
func (p *panel) CreateRenderer() fyne.WidgetRenderer { return &panelRenderer{owner: p} }

type panelRenderer struct {
	owner *panel
}

func (r *panelRenderer) Layout(size fyne.Size) {
	r.owner.surface.Resize(size)
	inner := size.Subtract(fyne.NewSize(r.owner.pad*2, r.owner.pad*2))
	if inner.Width < 0 {
		inner.Width = 0
	}
	if inner.Height < 0 {
		inner.Height = 0
	}
	r.owner.body.Resize(inner)
	r.owner.body.Move(fyne.NewPos(r.owner.pad, r.owner.pad))
}

func (r *panelRenderer) MinSize() fyne.Size           { return r.owner.body.MinSize().Add(fyne.NewSize(r.owner.pad*2, r.owner.pad*2)) }
func (r *panelRenderer) Objects() []fyne.CanvasObject { return []fyne.CanvasObject{r.owner.surface, r.owner.body} }
func (r *panelRenderer) Refresh()                     { r.owner.surface.Refresh() }
func (r *panelRenderer) Destroy()                     {}

// fieldLabelWidth is the label column shared by every form row, so that fields
// line up across a panel regardless of how long their captions are.
const fieldLabelWidth float32 = 190

// labelColumn gives its object a fixed width and reports exactly that width as
// its minimum, whatever the text inside it needs. Every form row shares it, so
// the input column starts at the same x on every row and a long or translated
// caption cannot shove the fields sideways.
type labelColumn struct{ width float32 }

func (c labelColumn) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	for _, o := range objects {
		o.Move(fyne.NewPos(0, 0))
		o.Resize(fyne.NewSize(c.width, size.Height))
	}
}

func (c labelColumn) MinSize(objects []fyne.CanvasObject) fyne.Size {
	h := float32(0)
	for _, o := range objects {
		if m := o.MinSize(); m.Height > h {
			h = m.Height
		}
	}
	if h < 20 {
		h = 20
	}
	return fyne.NewSize(c.width, h)
}

// fieldRow puts a caption beside an input. The control goes in the *centre* slot of
// the border: Fyne only gives a leading or trailing object its MinSize, so a
// control placed there is squeezed to a couple of characters wide and its caret
// ends up outside the card. The centre slot gets every pixel that is left.
func fieldRow(pal Palette, caption string, w fyne.CanvasObject) *fyne.Container {
	l := widget.NewLabel(caption)
	l.Importance = widget.LowImportance
	// The theme maps ColorNameDisabled to pal.TextMuted, which is the caption
	// colour every other panel uses; a label rather than canvas.Text because a
	// label truncates instead of overflowing into the input.
	l.Truncation = fyne.TextTruncateEllipsis
	col := container.New(labelColumn{width: fieldLabelWidth}, l)
	return container.NewBorder(nil, nil, col, nil, container.NewPadded(w))
}

// helpLine is the muted explanation under a field. WhiteDNS Desktop shows the
// same advice behind a question mark; a static line needs no hovering and copies
// into a bug report.
func helpLine(pal Palette, text string) *widget.Label {
	l := widget.NewLabel(text)
	l.Wrapping = fyne.TextWrapWord
	l.Importance = widget.LowImportance
	return l
}

// compactRow puts a caption above an input.
//
// The filter bar of the scanner holds three of them side by side, and the
// wide label column of fieldRow would push the controls off the panel.
func compactRow(caption string, w fyne.CanvasObject) *fyne.Container {
	l := widget.NewLabel(caption)
	l.Importance = widget.LowImportance
	l.Truncation = fyne.TextTruncateEllipsis
	return container.NewVBox(l, w)
}

// bounded lays its children out at the full available size while reporting a
// small, fixed MinSize. A widget.Table otherwise asks for the sum of its column
// widths, which pushed whole pages wider than the window and clipped the input
// fields sitting above them.
type bounded struct{ min fyne.Size }

func (b bounded) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	for _, o := range objects {
		o.Move(fyne.NewPos(0, 0))
		o.Resize(size)
	}
}

func (b bounded) MinSize(objects []fyne.CanvasObject) fyne.Size { return b.min }

// boundedBox wraps w so that it fills the space given to it but never asks for
// more than min.
func boundedBox(w fyne.CanvasObject, min fyne.Size) *fyne.Container {
	return container.New(bounded{min}, w)
}

// kv renders a muted label on the left and its value on the right.
func kv(pal Palette, label, value string) *fyne.Container {
	l := canvas.NewText(label, pal.TextMuted)
	l.TextSize = 12
	v := canvas.NewText(value, pal.Text)
	v.TextSize = 14
	return container.NewBorder(nil, nil, l, v)
}

// value returns the value canvas so a caller can update it in place.
func kvLive(pal Palette, label string) (*fyne.Container, *canvas.Text) {
	l := canvas.NewText(label, pal.TextMuted)
	l.TextSize = 12
	v := canvas.NewText("—", pal.Text)
	v.TextSize = 14
	v.Alignment = fyne.TextAlignTrailing
	return container.NewBorder(nil, nil, l, v), v
}

// statTile is one of the small numeric cards on the home screen.
type statTile struct {
	*panel
	title *canvas.Text
	value *canvas.Text
}

func newStatTile(pal Palette, title string) *statTile {
	t := canvas.NewText(title, pal.TextMuted)
	t.TextSize = 11
	v := canvas.NewText("—", pal.Text)
	v.TextSize = 20
	v.TextStyle = fyne.TextStyle{Bold: true}
	s := &statTile{title: t, value: v}
	s.panel = newPanel(pal, container.NewVBox(t, v))
	return s
}

func (s *statTile) set(value string) {
	if s.value.Text == value {
		return
	}
	s.value.Text = value
	s.value.Refresh()
	s.panel.Refresh()
}

// sectionTitle is the small uppercase group heading inside a page.
func sectionTitle(pal Palette, text string) *canvas.Text {
	t := canvas.NewText(strings.ToUpper(text), pal.TextMuted)
	t.TextSize = 11
	t.TextStyle = fyne.TextStyle{Bold: true}
	return t
}

// heading is a page title.
func heading(pal Palette, text string) *canvas.Text {
	t := canvas.NewText(text, pal.Text)
	t.TextSize = 24
	t.TextStyle = fyne.TextStyle{Bold: true}
	return t
}

// subtitle is the grey line under a page title.
func subtitle(pal Palette, text string) *canvas.Text {
	t := canvas.NewText(text, pal.TextMuted)
	t.TextSize = 13
	return t
}

// sparkline plots upload and download rates as mirrored bars around a centre
// line — the desktop counterpart of the Android traffic graph.
type sparkline struct {
	widget.BaseWidget
	pal Palette

	mu     sync.Mutex
	series []engine.Sample
	peak   int64
	bars   []fyne.CanvasObject
	size   fyne.Size
}

func newSparkline(pal Palette) *sparkline {
	s := &sparkline{pal: pal, peak: 8 * 1024}
	s.ExtendBaseWidget(s)
	return s
}

// SetSeries replaces the plotted data and repaints.
func (s *sparkline) SetSeries(series []engine.Sample) {
	s.mu.Lock()
	s.series = series
	var peak int64 = 8 * 1024
	for _, v := range series {
		if v.UpRate > peak {
			peak = v.UpRate
		}
		if v.DownRate > peak {
			peak = v.DownRate
		}
	}
	s.peak = peak
	s.mu.Unlock()
	s.Refresh()
}

// MinSize keeps the graph readable at small window sizes.
func (s *sparkline) MinSize() fyne.Size { return fyne.NewSize(260, 130) }

// CreateRenderer returns the painter.
func (s *sparkline) CreateRenderer() fyne.WidgetRenderer { return &sparkRenderer{s: s} }

type sparkRenderer struct {
	s     *sparkline
	mid   *canvas.Line
	bars  []fyne.CanvasObject
	once  bool
}

func (r *sparkRenderer) ensure() {
	if r.once {
		return
	}
	r.mid = canvas.NewLine(r.s.pal.Border)
	r.mid.StrokeWidth = 1
	r.once = true
}

func (r *sparkRenderer) Layout(size fyne.Size) {
	r.ensure()
	r.s.mu.Lock()
	r.s.size = size
	r.s.mu.Unlock()
	r.mid.Position1 = fyne.NewPos(0, size.Height/2)
	r.mid.Position2 = fyne.NewPos(size.Width, size.Height/2)
	r.rebuild(size)
}

func (r *sparkRenderer) MinSize() fyne.Size { return r.s.MinSize() }

func (r *sparkRenderer) Objects() []fyne.CanvasObject {
	r.ensure()
	out := make([]fyne.CanvasObject, 0, len(r.bars)+1)
	out = append(out, r.mid)
	return append(out, r.bars...)
}

func (r *sparkRenderer) Refresh() {
	r.s.mu.Lock()
	size := r.s.size
	r.s.mu.Unlock()
	if size.Width > 0 && size.Height > 0 {
		r.rebuild(size)
	}
}

func (r *sparkRenderer) Destroy() {}

func (r *sparkRenderer) rebuild(size fyne.Size) {
	r.s.mu.Lock()
	series := r.s.series
	peak := r.s.peak
	r.s.mu.Unlock()

	n := len(series)
	if n == 0 || peak <= 0 {
		r.bars = nil
		return
	}
	slot := size.Width / float32(n)
	barW := slot * 0.66
	if barW < 1 {
		barW = 1
	}
	half := size.Height / 2
	r.bars = make([]fyne.CanvasObject, 0, n*2)
	for i, s := range series {
		x := float32(i)*slot + (slot-barW)/2
		if s.DownRate > 0 {
			h := float32(s.DownRate) / float32(peak) * half
			bar := canvas.NewRectangle(r.s.pal.Primary)
			bar.CornerRadius = 1
			bar.Resize(fyne.NewSize(barW, h))
			bar.Move(fyne.NewPos(x, half))
			r.bars = append(r.bars, bar)
		}
		if s.UpRate > 0 {
			h := float32(s.UpRate) / float32(peak) * half
			bar := canvas.NewRectangle(r.s.pal.Secondary)
			bar.CornerRadius = 1
			bar.Resize(fyne.NewSize(barW, h))
			bar.Move(fyne.NewPos(x, half-h))
			r.bars = append(r.bars, bar)
		}
	}
}

// formatBytes renders a byte count with binary units.
func formatBytes(b int64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := int64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	if exp >= len("KMGTPE") {
		exp = len("KMGTPE") - 1
	}
	return fmt.Sprintf("%.1f %ciB", float64(b)/float64(div), "KMGTPE"[exp])
}

// formatRate renders a per-second throughput value.
func formatRate(b int64) string { return formatBytes(b) + "/s" }

// formatDuration renders an elapsed session as h:mm:ss or mm:ss.
func formatDuration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	h := int(d.Hours())
	m := int(d.Minutes()) % 60
	s := int(d.Seconds()) % 60
	if h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, m, s)
	}
	return fmt.Sprintf("%02d:%02d", m, s)
}

// stateColor maps a lifecycle state to its brand colour.
func stateColor(pal Palette, st engine.State) color.NRGBA {
	switch st {
	case engine.StateConnected:
		return pal.Connected
	case engine.StateConnecting:
		return pal.Connecting
	case engine.StateReconnecting:
		// Deliberately not the connecting colour: the tunnel was up and fell
		// over, and that distinction is the whole point of the status dot.
		return pal.Warning
	case engine.StateError:
		return pal.Disconnected
	default:
		return pal.TextMuted
	}
}

// truncate shortens long values (URLs, keys) for narrow columns.
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	if n <= 1 {
		return s[:n]
	}
	return s[:n-1] + "…"
}
