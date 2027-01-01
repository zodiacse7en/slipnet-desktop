package gui

import (
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/zodiacse7en/slipnet-desktop/internal/model"
)

// resolverList edits a list of resolvers.
//
// It is a list and not a text box. A box with twenty addresses in it is a
// black rectangle with two scrollbars: nobody can tell what is in it, and
// one long line scrolls sideways out of sight. Here every resolver is a row
// of its own that can be read, and removed with the button beside it.
type resolverList struct {
	app      *App
	items    []model.Resolver
	entry    *widget.Entry
	rows     *fyne.Container
	scroll   *container.Scroll
	onChange func()
}

// newResolverList builds the editor for a set of resolvers.
func newResolverList(app *App, items []model.Resolver, onChange func()) *resolverList {
	r := &resolverList{app: app, items: items, onChange: onChange}
	r.entry = widget.NewEntry()
	r.entry.SetPlaceHolder("8.8.8.8")
	r.entry.OnSubmitted = func(string) { r.add() }
	r.rows = container.NewVBox()
	r.scroll = container.NewVScroll(r.rows)
	r.scroll.SetMinSize(fyne.NewSize(300, 104))
	r.refresh()
	return r
}

// refresh redraws the rows after a change to the list.
func (r *resolverList) refresh() {
	pal := r.app.palette()
	r.rows.RemoveAll()
	for i := range r.items {
		idx := i
		text := r.items[idx].Display()
		if text == "" {
			continue
		}
		label := canvas.NewText(text, pal.Text)
		label.TextSize = 13
		row := container.NewBorder(nil, nil, nil,
			widget.NewButtonWithIcon("", theme.DeleteIcon(), func() { r.remove(idx) }),
			label)
		r.rows.Add(row)
	}
	r.rows.Refresh()
}

// add takes the text in the entry and appends it to the list.
func (r *resolverList) add() {
	text := strings.TrimSpace(r.entry.Text)
	if text == "" {
		return
	}
	parsed := model.ParseResolverList(text)
	if len(parsed) == 0 {
		return
	}
	r.items = model.MergeResolvers(r.items, parsed, 0)
	r.entry.SetText("")
	r.refresh()
	r.changed()
}

// remove drops one resolver.
func (r *resolverList) remove(i int) {
	if i < 0 || i >= len(r.items) {
		return
	}
	r.items = append(r.items[:i], r.items[i+1:]...)
	r.refresh()
	r.changed()
}

// set replaces the whole list.
func (r *resolverList) set(items []model.Resolver) {
	r.items = items
	r.refresh()
	r.changed()
}

// merge adds a set of resolvers to the list, keeping the ones already there.
func (r *resolverList) merge(items []model.Resolver) {
	if len(items) == 0 {
		return
	}
	r.items = model.MergeResolvers(r.items, items, 0)
	r.refresh()
	r.changed()
}

// values returns the resolvers in the list.
func (r *resolverList) values() []model.Resolver {
	out := make([]model.Resolver, 0, len(r.items))
	for _, item := range r.items {
		if item.Host == "" {
			continue
		}
		out = append(out, item)
	}
	return out
}

// changed tells the caller that the list changed.
func (r *resolverList) changed() {
	if r.onChange != nil {
		r.onChange()
	}
}

// container renders the list with the entry and the add button under it.
func (r *resolverList) container() fyne.CanvasObject {
	add := widget.NewButtonWithIcon(tr("common.add"), theme.ContentAddIcon(), r.add)
	entry := container.NewBorder(nil, nil, nil, add, r.entry)
	return container.NewVBox(r.scroll, entry)
}
