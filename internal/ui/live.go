package ui

import (
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
)

// Live is a self-rewriting status line on a TTY (spinner · stage · timers · stepper),
// or "[section] message" log lines otherwise.
type Live struct {
	mu       sync.Mutex
	w        io.Writer
	tty      bool
	quiet    bool
	section  string
	msg      string
	start    time.Time
	secStart time.Time
	steps    []string
	done     map[string]bool
	stop     chan struct{}
	finished chan struct{}
	shown    bool
	width    func() int
}

var frames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// NewLive starts the status line. quiet suppresses all progress output.
func NewLive(w io.Writer, tty, quiet bool) *Live {
	l := &Live{w: w, tty: tty, quiet: quiet, start: time.Now(), secStart: time.Now(), done: map[string]bool{},
		stop: make(chan struct{}), finished: make(chan struct{}), width: termWidth}
	if tty && !quiet {
		go l.loop()
	} else {
		close(l.finished)
	}
	return l
}

// Steps declares the stages shown in the stepper (e.g. system, cpu, disk, net, ip).
func (l *Live) Steps(s ...string) {
	l.mu.Lock()
	l.steps = s
	l.mu.Unlock()
}

func (l *Live) loop() {
	defer close(l.finished)
	tk := time.NewTicker(80 * time.Millisecond)
	defer tk.Stop()
	i := 0
	for {
		select {
		case <-l.stop:
			return
		case <-tk.C:
			l.mu.Lock()
			if l.section != "" {
				l.draw(i)
			}
			l.mu.Unlock()
			i++
		}
	}
}

func clock(d time.Duration) string {
	d = d.Round(time.Second)
	if d >= time.Hour {
		return fmt.Sprintf("%d:%02d:%02d", int(d.Hours()), int(d.Minutes())%60, int(d.Seconds())%60)
	}
	return fmt.Sprintf("%02d:%02d", int(d.Minutes()), int(d.Seconds())%60)
}

func (l *Live) stepper() string {
	var p []string
	for _, s := range l.steps {
		switch {
		case l.done[s]:
			p = append(p, Green("✓")+Dim(s))
		case s == l.section:
			p = append(p, Cyan("●")+Bold(s))
		default:
			p = append(p, Dim("○"+s))
		}
	}
	return strings.Join(p, " ")
}

// Line renders the status line for spinner frame i (exported for tests).
func (l *Live) Line(i int, width int) string {
	fr := frames[i%len(frames)]
	if Color {
		t := float64(i%24) / 23
		if t > 0.5 {
			t = 1 - t
		}
		fr = Style().Bold(true).Foreground(Ramp(t*2, gPurple, gCyan).Color()).Render(fr)
	}
	now := time.Now()
	head := fmt.Sprintf("%s %s %s", fr, Bold(strings.ToUpper(l.section)), Text(l.msg))
	tm := Dim(clock(now.Sub(l.secStart))) + Dim(" · ") + Key(clock(now.Sub(l.start)))
	st := l.stepper()
	full := head + "  " + tm + "  " + st
	switch {
	case VisibleLen(full) <= width:
		return full
	case VisibleLen(head+"  "+tm) <= width:
		return head + "  " + tm
	}
	return Truncate(head, width)
}

func (l *Live) draw(i int) {
	fmt.Fprintf(l.w, "\r\x1b[2K%s", l.Line(i, l.width()-1))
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
	if section != l.section {
		if l.section != "" {
			l.done[l.section] = true
		}
		l.secStart = time.Now()
	}
	l.section, l.msg = section, msg
	if l.quiet {
		return
	}
	if !l.tty {
		fmt.Fprintf(l.w, "[%s] %s\n", section, msg)
	}
}

// Complete marks a stage as finished in the stepper.
func (l *Live) Complete(section string) {
	l.mu.Lock()
	l.done[section] = true
	l.mu.Unlock()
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
	<-l.finished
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
