package report

import (
	"fmt"
	"strings"

	"github.com/PalMeany/tested-cli/internal/membench"
	"github.com/PalMeany/tested-cli/internal/ui"
)

// memNote explains how the memory numbers were taken.
const memNote = "best pass, GB = 1e9 bytes; copy counts read + write (STREAM); latency = dependent loads over a random cycle of 64-byte lines"

func memKernels(m *membench.Result) []*membench.BW {
	var out []*membench.BW
	for _, k := range []*membench.BW{m.Read, m.Write, m.Copy} {
		if k != nil {
			out = append(out, k)
		}
	}
	return out
}

func gbps(v float64) string {
	if v <= 0 {
		return "—"
	}
	return fmt.Sprintf("%.1f GB/s", v)
}

func scalingX(v float64) string {
	if v <= 0 {
		return "—"
	}
	return fmt.Sprintf("%.2f×", v)
}

func latLevels(m *membench.Result) string {
	var p []string
	for _, l := range m.Levels {
		p = append(p, fmt.Sprintf("%s %s %.1f ns", l.Label, membench.SizeLabel(l.Bytes), l.NS))
	}
	return strings.Join(p, " · ")
}

func memSub(m *membench.Result) string {
	return fmt.Sprintf("bandwidth & latency · %s buffer · %d threads", membench.SizeLabel(m.BufferBytes), m.Threads)
}

// memTables is the plain-text / markdown Memory section.
func (r *Report) memTables() []Table {
	m := r.Mem
	if m == nil {
		return nil
	}
	t := Table{Title: "Memory · " + memSub(m), Headers: []string{"kernel", "1 thread", fmt.Sprintf("%d threads", m.Threads), "scaling", "cv"}, Right: map[int]bool{1: true, 2: true, 3: true, 4: true}}
	for _, k := range memKernels(m) {
		t.Rows = append(t.Rows, []string{k.Kernel, gbps(k.Single), gbps(k.Multi), scalingX(k.Scaling), pct(k.CV)})
	}
	if len(m.Levels) > 0 {
		t.Rows = append(t.Rows, []string{"latency", "", "", "", ""})
		for _, l := range m.Levels {
			t.Rows = append(t.Rows, []string{fmt.Sprintf("  %s (%s)", l.Label, membench.SizeLabel(l.Bytes)), fmt.Sprintf("%.1f ns", l.NS), "", "", ""})
		}
	}
	notes := []string{memNote}
	if m.Error != "" {
		notes = append([]string{"error: " + m.Error}, notes...)
	}
	notes = append(notes, m.Warnings...)
	t.Note = strings.Join(notes, " · ")
	if len(t.Rows) == 0 && m.Error != "" {
		t.Rows = [][]string{{"error", m.Error}}
	}
	return []Table{t}
}

// memBox is the TUI Memory box.
func (r *Report) memBox(w int) string {
	m := r.Mem
	if m == nil {
		return ""
	}
	iw := w - 4
	var mt []metric
	if k := m.Read; k != nil && k.Single > 0 {
		f := logFrac(k.Single, 2, 40)
		mt = append(mt, metric{"Read 1 thread", f, gbps(k.Single), ui.LevelOf(f), "12+ GB/s for A"})
		if k.Multi > 0 {
			f := logFrac(k.Multi, 4, 120)
			lv := ui.LevelOf(f)
			if m.Threads >= 4 && k.Scaling < 1.3 {
				lv = 1
			}
			mt = append(mt, metric{"Read all threads", f, gbps(k.Multi), lv, fmt.Sprintf("%s over %d threads", scalingX(k.Scaling), m.Threads)})
		}
	}
	if m.LatencyNS > 0 {
		f := 1 - logFrac(m.LatencyNS, 70, 400)
		mt = append(mt, metric{"Latency", f, fmt.Sprintf("%.0f ns", m.LatencyNS), ui.LevelOf(f), "random access, " + membench.SizeLabel(levelBytes(m, "RAM"))})
	}
	var body []string
	if len(mt) > 0 {
		body = metrics(mt, iw)
	}
	t := Table{Headers: []string{"kernel", "1 thread", fmt.Sprintf("%d threads", m.Threads), "scaling", "cv"}, Right: map[int]bool{1: true, 2: true, 3: true, 4: true}}
	for _, k := range memKernels(m) {
		t.Rows = append(t.Rows, []string{k.Kernel, gbps(k.Single), gbps(k.Multi), scalingX(k.Scaling), pct(k.CV)})
	}
	if len(t.Rows) > 0 {
		body = append(body, "")
		body = append(body, grid(t, iw)...)
	}
	var notes []string
	if m.Error != "" {
		notes = append(notes, "error: "+m.Error)
	}
	if len(m.Levels) > 0 {
		notes = append(notes, "latency "+latLevels(m))
	}
	notes = append(notes, m.Warnings...)
	notes = append(notes, memNote)
	body = append(body, wrapDim(strings.Join(notes, " · "), iw)...)
	body = append(body, reasons(GradeMem(m))...)
	return ui.Box(title("▦", "Memory", memSub(m)), r.badge("Mem"), body, w)
}

func levelBytes(m *membench.Result, label string) int64 {
	for _, l := range m.Levels {
		if l.Label == label {
			return l.Bytes
		}
	}
	return m.BufferBytes
}
