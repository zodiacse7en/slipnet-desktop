// Package logx is a small publish/subscribe log bus. The engine and the
// tunnel backends write here; the GUI renders it. It keeps a bounded history
// so the log page can be reopened without losing context.
package logx

import (
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Level orders the severity of an entry.
type Level int

// Severity levels, low to high.
const (
	LevelDebug Level = iota
	LevelInfo
	LevelWarn
	LevelError
)

// ParseLevel maps a textual level (case-insensitive) to a Level.
func ParseLevel(s string) Level {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "debug":
		return LevelDebug
	case "warn", "warning":
		return LevelWarn
	case "error", "err":
		return LevelError
	default:
		return LevelInfo
	}
}

func (l Level) String() string {
	switch l {
	case LevelDebug:
		return "DEBUG"
	case LevelWarn:
		return "WARN"
	case LevelError:
		return "ERROR"
	default:
		return "INFO"
	}
}

// Entry is one log line.
type Entry struct {
	When   time.Time
	Level  Level
	Tag    string
	Text   string
}

// Format renders "15:04:05.123 INFO [engine] message".
func (e Entry) Format() string {
	tag := e.Tag
	if tag != "" {
		tag = " [" + tag + "]"
	}
	return fmt.Sprintf("%s %-5s%s %s", e.When.Local().Format("15:04:05.000"), e.Level, tag, e.Text)
}

// Bus stores history and fans out to subscribers.
type Bus struct {
	mu       sync.Mutex
	history  []Entry
	cap      int
	subs     map[*subscription]struct{}
	minLevel atomic.Int32
}

// NewBus returns a bus keeping the last capacity entries.
func NewBus(capacity int) *Bus {
	if capacity <= 0 {
		capacity = 4000
	}
	b := &Bus{cap: capacity, subs: map[*subscription]struct{}{}}
	b.minLevel.Store(int32(LevelInfo))
	return b
}

// SetMinLevel drops entries below level before they are stored.
func (b *Bus) SetMinLevel(level Level) { b.minLevel.Store(int32(level)) }

// MinLevel reports the current filter.
func (b *Bus) MinLevel() Level { return Level(b.minLevel.Load()) }

// Logger returns a Logger tagged with name.
func (b *Bus) Logger(name string) *Logger { return &Logger{bus: b, tag: name} }

// Logf appends an entry.
func (b *Bus) Logf(level Level, tag, format string, args ...any) {
	if level < b.MinLevel() {
		return
	}
	text := format
	if len(args) > 0 {
		text = fmt.Sprintf(format, args...)
	}
	e := Entry{When: time.Now(), Level: level, Tag: tag, Text: text}

	b.mu.Lock()
	b.history = append(b.history, e)
	if over := len(b.history) - b.cap; over > 0 {
		b.history = append([]Entry(nil), b.history[over:]...)
	}
	subs := make([]*subscription, 0, len(b.subs))
	for s := range b.subs {
		subs = append(subs, s)
	}
	b.mu.Unlock()

	for _, s := range subs {
		select {
		case s.ch <- e:
		default:
			// A stalled UI must never block the tunnel.
		}
	}
}

// History copies the retained entries with level at least min.
func (b *Bus) History(min Level) []Entry {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]Entry, 0, len(b.history))
	for _, e := range b.history {
		if e.Level >= min {
			out = append(out, e)
		}
	}
	return out
}

// Len is the number of retained entries.
func (b *Bus) Len() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.history)
}

// Clear forgets the history.
func (b *Bus) Clear() {
	b.mu.Lock()
	b.history = nil
	b.mu.Unlock()
}

type subscription struct{ ch chan Entry }

// Subscribe returns a channel fed with new entries. Call the returned
// function to stop. The channel is buffered and never blocks the writer.
func (b *Bus) Subscribe() (<-chan Entry, func()) {
	s := &subscription{ch: make(chan Entry, 256)}
	b.mu.Lock()
	b.subs[s] = struct{}{}
	b.mu.Unlock()
	return s.ch, func() {
		b.mu.Lock()
		delete(b.subs, s)
		b.mu.Unlock()
		close(s.ch)
	}
}

// Logger is a tagged handle onto a Bus.
type Logger struct {
	bus *Bus
	tag string
}

// Debugf logs at LevelDebug.
func (l *Logger) Debugf(format string, args ...any) {
	if l == nil || l.bus == nil {
		return
	}
	l.bus.Logf(LevelDebug, l.tag, format, args...)
}

// Infof logs at LevelInfo.
func (l *Logger) Infof(format string, args ...any) {
	if l == nil || l.bus == nil {
		return
	}
	l.bus.Logf(LevelInfo, l.tag, format, args...)
}

// Warnf logs at LevelWarn.
func (l *Logger) Warnf(format string, args ...any) {
	if l == nil || l.bus == nil {
		return
	}
	l.bus.Logf(LevelWarn, l.tag, format, args...)
}

// Errorf logs at LevelError.
func (l *Logger) Errorf(format string, args ...any) {
	if l == nil || l.bus == nil {
		return
	}
	l.bus.Logf(LevelError, l.tag, format, args...)
}

// Write implements io.Writer so third-party loggers can be redirected here.
func (l *Logger) Write(p []byte) (int, error) {
	txt := strings.TrimRight(string(p), "\r\n")
	if txt != "" {
		l.Infof("%s", txt)
	}
	return len(p), nil
}
