package gui

import (
	"image/color"
	"strings"
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"

	"github.com/zodiacse7en/slipnet-desktop/internal/engine"
)

func TestTranslationKeysHaveEnglish(t *testing.T) {
	// A key that exists only in Persian renders as its own name when the
	// language is switched back to English.
	for lang, table := range translations {
		for key := range table {
			if _, ok := english[key]; !ok {
				t.Errorf("%s: %q has no English entry", lang, key)
			}
		}
	}
}

func TestTranslationLookupFallsBack(t *testing.T) {
	i18n.setLang("en")
	if got := tr("home.connect"); got == "home.connect" || got == "" {
		t.Errorf("tr(home.connect) = %q", got)
	}
	if got := tr("no.such.key"); got != "no.such.key" {
		t.Errorf("an unknown key should echo, got %q", got)
	}

	i18n.setLang("fa")
	if got := tr("nav.home"); got == "Home" || got == "" || got == "nav.home" {
		t.Errorf("Persian was not applied: %q", got)
	}
	// Keys missing from the Persian table still resolve through English.
	if got := tr("logs.autoscroll"); got == "" || got == "logs.autoscroll" {
		t.Errorf("fallback broken: %q", got)
	}
	i18n.setLang("en")

	// An unknown language must not blank the interface.
	i18n.setLang("de")
	if i18n.lang != "en" {
		t.Errorf("unknown language kept as %q", i18n.lang)
	}
	i18n.setLang("en")
}

func TestPalettesAreComplete(t *testing.T) {
	modes := []ThemeID{ThemeSystem, ThemeDark, ThemeLight, ThemeAMOLED}
	for _, mode := range modes {
		for accent := range Accents {
			p := NewPalette(mode, accent)
			for name, c := range map[string]color.NRGBA{
				"Primary":      p.Primary,
				"Background":   p.Background,
				"Surface":      p.Surface,
				"Border":       p.Border,
				"Text":         p.Text,
				"TextMuted":    p.TextMuted,
				"Connected":    p.Connected,
				"Disconnected": p.Disconnected,
				"Connecting":   p.Connecting,
				"Warning":      p.Warning,
			} {
				if c.A == 0 {
					t.Errorf("%s/%s: %s is transparent", mode, accent, name)
				}
			}
			if p.Background == (color.NRGBA{}) {
				t.Errorf("%s/%s: an empty background", mode, accent)
			}
		}
	}
}

func TestAMOLEDIsPureBlack(t *testing.T) {
	p := NewPalette(ThemeAMOLED, "blue")
	if p.Background != (color.NRGBA{R: 0, G: 0, B: 0, A: 255}) {
		t.Errorf("amoled background = %+v", p.Background)
	}
	dark := NewPalette(ThemeDark, "blue")
	if dark.Background == p.Background {
		t.Error("amoled must be darker than the ordinary dark theme")
	}
}

func TestStateColoursDiffer(t *testing.T) {
	p := NewPalette(ThemeDark, "blue")
	seen := map[color.NRGBA]engine.State{}
	for _, st := range []engine.State{
		engine.StateDisconnected, engine.StateConnecting, engine.StateConnected,
		engine.StateReconnecting, engine.StateError,
	} {
		c := stateColor(p, st)
		if other, ok := seen[c]; ok && other != st {
			t.Errorf("%s and %s share a colour", st, other)
		}
		seen[c] = st
	}
	if stateColor(p, engine.StateConnected) != p.Connected {
		t.Error("a live tunnel must read as connected")
	}
}

func TestUnknownAccentFallsBack(t *testing.T) {
	want := NewPalette(ThemeDark, "blue")
	got := NewPalette(ThemeDark, "not-a-colour")
	if got.Primary != want.Primary {
		t.Errorf("an unknown accent changed the primary colour: %+v vs %+v", got.Primary, want.Primary)
	}
}

func TestFormattingHelpers(t *testing.T) {
	if got := formatBytes(0); got != "0 B" {
		t.Errorf("formatBytes(0) = %q", got)
	}
	if got := formatBytes(999); got != "999 B" {
		t.Errorf("formatBytes(999) = %q", got)
	}
	if got := formatBytes(2048); !strings.Contains(got, "KiB") {
		t.Errorf("formatBytes(2048) = %q", got)
	}
	if got := formatRate(1024 * 1024); !strings.HasSuffix(got, "/s") {
		t.Errorf("formatRate = %q", got)
	}
	if got := truncate("abcdef", 4); len([]rune(got)) > 4 || !strings.HasSuffix(got, "…") {
		t.Errorf("truncate = %q", got)
	}
	if got := truncate("abc", 10); got != "abc" {
		t.Errorf("truncate below the limit changed the text: %q", got)
	}
}

func TestFormatDuration(t *testing.T) {
	cases := []struct {
		secs int
		want string
	}{
		{0, "00:00"},
		{59, "00:59"},
		{60, "01:00"},
		{3599, "59:59"},
		{3600, "1:00:00"},
		{3661, "1:01:01"},
		{-5, "00:00"},
	}
	for _, c := range cases {
		got := formatDuration(time.Duration(c.secs) * time.Second)
		if got != c.want {
			t.Errorf("formatDuration(%ds) = %q, want %q", c.secs, got, c.want)
		}
	}
}

func TestBoundedBoxCapsTheRequestedWidth(t *testing.T) {
	// A widget.Table reports the sum of its column widths as its minimum, which is
	// what pushed the scanner page wider than the window and clipped the fields.
	box := boundedBox(widget.NewLabel("a label that would rather have a lot of width"), fyne.NewSize(240, 90))
	if got := box.MinSize().Width; got > 240 {
		t.Errorf("bounded box min width = %.0f, want at most 240", got)
	}
	if got := box.MinSize().Height; got > 90 {
		t.Errorf("bounded box min height = %.0f, want at most 90", got)
	}
}

func TestFieldRowKeepsTheLabelColumnStable(t *testing.T) {
	// An Entry builds its renderer on the first MinSize call, which needs a theme
	// and a driver; with no app running that dereferences a nil and panics the
	// whole test binary rather than failing one case.
	app := test.NewApp()
	defer app.Quit()

	// The caption lives in a fixed column so that fields line up; the row must not
	// grow with the width of the caption.
	wide := fieldRow(NewPalette(ThemeDark, "blue"), "A very long caption for a field", widget.NewEntry())
	narrow := fieldRow(NewPalette(ThemeDark, "blue"), "Id", widget.NewEntry())
	if got := wide.MinSize().Width - narrow.MinSize().Width; got > 1 {
		t.Errorf("caption width leaks into the row: %.0f difference", got)
	}
}

func TestDiagnosticsRedactSecrets(t *testing.T) {
	in := "connect slipnet://k=abcdef123@t.example.com key=deadbeef password=hunter2 token=tok3n"
	out := redact(in)
	for _, secret := range []string{"abcdef123", "deadbeef", "hunter2", "tok3n"} {
		if strings.Contains(out, secret) {
			t.Errorf("%q survived redaction: %s", secret, out)
		}
	}
	if !strings.Contains(out, "t.example.com") && !strings.Contains(out, "[config redacted]") {
		t.Errorf("nothing was redacted: %s", out)
	}
}
