package gui

import (
	"fmt"
	"io"
	"strings"
	"sync"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/zodiacse7en/slipnet-desktop/internal/logx"
)

// logsPage renders the shared log bus. A one-column table is used instead of a
// text widget: it virtualises rows, so tens of thousands of tunnel log lines
// stay cheap to display.
type logsPage struct {
	app *App
	pal Palette

	root  fyne.CanvasObject
	table *widget.Table

	mu      sync.Mutex
	all     []logx.Entry
	visible []logx.Entry

	filter   *widget.Entry
	debug    *widget.Check
	autoScrl *widget.Check
	countTx  *canvas.Text
}

func newLogsPage(a *App) *logsPage {
	pal := a.palette()
	l := &logsPage{app: a, pal: pal}

	l.countTx = subtitle(pal, "")
	l.filter = widget.NewEntry()
	l.filter.SetPlaceHolder(tr("logs.filter"))
	l.filter.OnChanged = func(string) { l.refresh() }
	l.debug = widget.NewCheck(tr("logs.debug"), func(on bool) {
		if on {
			a.bus.SetMinLevel(logx.LevelDebug)
		} else {
			a.bus.SetMinLevel(logx.LevelInfo)
		}
		l.reload()
	})
	l.debug.Checked = a.store.Settings().DebugLog
	l.debug.Refresh()
	l.autoScrl = widget.NewCheck(tr("logs.autoscroll"), nil)
	l.autoScrl.Checked = true

	clearBtn := widget.NewButtonWithIcon(tr("logs.clear"), theme.DeleteIcon(), func() {
		a.bus.Clear()
		l.reload()
	})
	copyBtn := widget.NewButtonWithIcon(tr("logs.copy"), theme.ContentCopyIcon(), func() {
		a.clipboardCopy(l.text())
	})
	saveBtn := widget.NewButtonWithIcon(tr("logs.save"), theme.DocumentSaveIcon(), l.save)

	header := container.NewBorder(nil, nil,
		container.NewVBox(heading(pal, tr("logs.title")), l.countTx),
		container.NewHBox(container.NewPadded(copyBtn), container.NewPadded(saveBtn), container.NewPadded(clearBtn)),
		nil)

	// The filter is the centre object so it takes the width of the page; a leading
	// or trailing object only ever gets its MinSize, which made it unreadable.
	tools := container.NewBorder(nil, nil, nil,
		container.NewHBox(container.NewPadded(l.debug), container.NewPadded(l.autoScrl)),
		container.NewPadded(l.filter))

	l.table = widget.NewTable(
		func() (int, int) {
			l.mu.Lock()
			defer l.mu.Unlock()
			return len(l.visible), 1
		},
		func() fyne.CanvasObject {
			t := canvas.NewText("", pal.Text)
			t.TextSize = 12
			return t
		},
		func(id widget.TableCellID, obj fyne.CanvasObject) {
			t, ok := obj.(*canvas.Text)
			if !ok {
				return
			}
			l.mu.Lock()
			defer l.mu.Unlock()
			if id.Row >= len(l.visible) {
				return
			}
			e := l.visible[id.Row]
			t.Text = e.Format()
			switch e.Level {
			case logx.LevelError:
				t.Color = pal.Disconnected
			case logx.LevelWarn:
				t.Color = pal.Warning
			case logx.LevelDebug:
				t.Color = pal.TextMuted
			default:
				t.Color = pal.Text
			}
			t.Refresh()
		},
	)

	l.root = container.NewBorder(container.NewVBox(header, container.NewPadded(tools)), nil, nil, nil,
		boundedBox(l.table, fyne.NewSize(560, 220)))
	l.reload()
	return l
}

func (l *logsPage) container() fyne.CanvasObject { return l.root }

// reload copies the retained history from the bus.
func (l *logsPage) reload() {
	entries := l.app.bus.History(logx.LevelDebug)
	l.mu.Lock()
	l.all = entries
	l.mu.Unlock()
	l.refresh()
}

// append adds live entries without re-reading the whole history.
func (l *logsPage) append(batch []logx.Entry) {
	if len(batch) == 0 {
		return
	}
	l.mu.Lock()
	l.all = append(l.all, batch...)
	if over := len(l.all) - 20000; over > 0 {
		l.all = l.all[over:]
	}
	l.mu.Unlock()
	l.refresh()
	if l.autoScrl.Checked && l.table != nil {
		l.mu.Lock()
		n := len(l.visible)
		l.mu.Unlock()
		if n > 0 {
			l.table.ScrollToBottom()
		}
	}
}

// refresh re-filters the visible rows and updates the counter.
func (l *logsPage) refresh() {
	needle := strings.ToLower(strings.TrimSpace(l.filter.Text))
	l.mu.Lock()
	all := l.all
	visible := make([]logx.Entry, 0, len(all))
	for _, e := range all {
		if needle == "" || strings.Contains(strings.ToLower(e.Format()), needle) {
			visible = append(visible, e)
		}
	}
	l.visible = visible
	n := len(visible)
	l.mu.Unlock()

	l.countTx.Text = fmt.Sprintf("%d lines", n)
	l.countTx.Refresh()
	l.table.Refresh()
}

// text flattens the buffer for copy and save.
func (l *logsPage) text() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	b := &strings.Builder{}
	for _, e := range l.visible {
		b.WriteString(e.Format())
		b.WriteByte('\n')
	}
	return b.String()
}

func (l *logsPage) save() {
	dialog.ShowFileSave(func(w fyne.URIWriteCloser, err error) {
		if err != nil || w == nil {
			return
		}
		defer w.Close()
		if _, err := io.WriteString(w, l.text()); err != nil {
			l.app.errorDialog(err)
			return
		}
		l.app.bus.Logf(logx.LevelInfo, "ui", "log saved to %s", w.URI())
	}, l.app.win)
}
