// Package ui renders the live status line and colors (falls back to plain text when not a TTY).
package ui

import (
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Color enables ANSI colors.
var Color = true

func wrap(code, s string) string {
	if !Color {
		return s
	}
	return "\x1b[" + code + "m" + s + "\x1b[0m"
}

func Bold(s string) string   { return wrap("1", s) }
func Dim(s string) string    { return wrap("2", s) }
func Green(s string) string  { return wrap("32", s) }
func Yellow(s string) string { return wrap("33", s) }
func Red(s string) string    { return wrap("31", s) }
func Cyan(s string) string   { return wrap("36", s) }

// GradeColor colors a letter grade.
func GradeColor(g string) string {
	switch {
	case strings.HasPrefix(g, "A"):
		return Green(g)
	case g == "B":
		return Cyan(g)
	case g == "C":
		return Yellow(g)
	case g == "D", g == "F":
		return Red(g)
	}
	return Dim(g)
}

// IsTTY reports whether f is a character device.
func IsTTY(f *os.File) bool {
	st, err := f.Stat()
	if err != nil {
		return false
	}
	return st.Mode()&os.ModeCharDevice != 0
}

// Live is a single self-rewriting status line on a TTY, or phase log lines otherwise.
type Live struct {
	mu      sync.Mutex
	w       io.Writer
	tty     bool
	quiet   bool
	section string
	msg     string
	start   time.Time
	stop    chan struct{}
	done    chan struct{}
	shown   bool
}

var frames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// NewLive starts the status line. quiet suppresses all progress output.
func NewLive(w io.Writer, tty, quiet bool) *Live {
	l := &Live{w: w, tty: tty, quiet: quiet, start: time.Now(), stop: make(chan struct{}), done: make(chan struct{})}
	if tty && !quiet {
		go l.loop()
	} else {
		close(l.done)
	}
	return l
}

func (l *Live) loop() {
	defer close(l.done)
	tk := time.NewTicker(100 * time.Millisecond)
	defer tk.Stop()
	i := 0
	for {
		select {
		case <-l.stop:
			return
		case <-tk.C:
			l.mu.Lock()
			if l.section != "" {
				l.draw(frames[i%len(frames)])
			}
			l.mu.Unlock()
			i++
		}
	}
}

func (l *Live) draw(frame string) {
	el := time.Since(l.start).Round(time.Second)
	line := fmt.Sprintf("%s %s %s %s", Cyan(frame), Bold(l.section), l.msg, Dim(el.String()))
	line = Truncate(line, termWidth()-1)
	fmt.Fprintf(l.w, "\r\x1b[2K%s", line)
	l.shown = true
}

func (l *Live) clear() {
	if l.tty && l.shown {
		fmt.Fprint(l.w, "\r\x1b[2K")
		l.shown = false
	}
}

// Phase starts a new section/phase; printed as a line in plain mode.
func (l *Live) Phase(section, msg string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.section, l.msg = section, msg
	if l.quiet {
		return
	}
	if !l.tty {
		fmt.Fprintf(l.w, "[%s] %s\n", section, msg)
	}
}

// Tick updates the status text (TTY only).
func (l *Live) Tick(msg string) {
	l.mu.Lock()
	l.msg = msg
	l.mu.Unlock()
}

// Print writes persistent output above the status line.
func (l *Live) Print(w io.Writer, s string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.clear()
	io.WriteString(w, s)
}

// Done stops the status line.
func (l *Live) Done() {
	select {
	case <-l.stop:
	default:
		close(l.stop)
	}
	<-l.done
	l.mu.Lock()
	l.clear()
	l.section = ""
	l.mu.Unlock()
}

// Restore clears the line (used from signal handler).
func (l *Live) Restore() {
	if l.tty {
		fmt.Fprint(l.w, "\r\x1b[2K\x1b[0m")
	}
}

// VisibleLen is the printable width of s ignoring ANSI escapes.
func VisibleLen(s string) int {
	n := 0
	in := false
	for _, r := range s {
		switch {
		case r == '\x1b':
			in = true
		case in:
			if r == 'm' {
				in = false
			}
		default:
			n++
		}
	}
	return n
}

// Truncate cuts s to w visible runes keeping escapes balanced.
func Truncate(s string, w int) string {
	if w <= 0 || VisibleLen(s) <= w {
		return s
	}
	var b strings.Builder
	n := 0
	in := false
	for _, r := range s {
		if r == '\x1b' {
			in = true
		}
		if in {
			b.WriteRune(r)
			if r == 'm' {
				in = false
			}
			continue
		}
		if n >= w-1 {
			continue
		}
		b.WriteRune(r)
		n++
	}
	b.WriteString("…")
	if Color {
		b.WriteString("\x1b[0m")
	}
	return b.String()
}

// Pad right-pads s to w visible columns.
func Pad(s string, w int) string {
	if d := w - VisibleLen(s); d > 0 {
		return s + strings.Repeat(" ", d)
	}
	return s
}

// PadLeft left-pads s to w visible columns.
func PadLeft(s string, w int) string {
	if d := w - VisibleLen(s); d > 0 {
		return strings.Repeat(" ", d) + s
	}
	return s
}

var _ = utf8.RuneLen
