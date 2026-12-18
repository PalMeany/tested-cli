package report

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/PalMeany/tested-cli/internal/membench"
	"github.com/PalMeany/tested-cli/internal/ui"
)

// memNote explains how the memory numbers were taken.
const memNote = "best window, GB = 1e9 bytes; each thread on its own slice it faulted in itself (NUMA-local); copy counts read + write (STREAM) and uses the runtime memmove (non-temporal stores), write uses ordinary stores (each line is also read first); latency = dependent loads over a random cycle of 64-byte lines"

// memNoteShort / oversellNoteShort are the TUI versions.
const memNoteShort = "best window, GB = 1e9 B; NUMA-local slice per thread; copy = read + write via memmove (non-temporal), write = plain stores (line read first)"
const oversellNoteShort = "oversell lists signs, not proof: each signal alone has innocent explanations"

// oversellNote explains how to read the oversell verdict.
const oversellNote = "oversell = signs, not proof: a balloon, RAM that stalls when first touched or re-read (host swap / reclaim), identical pages slow to rewrite (host page sharing) and CPU steal each have innocent explanations alone; they add up to the level"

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

func nsf(v float64) string {
	if v <= 0 {
		return "—"
	}
	if v < 10 {
		return fmt.Sprintf("%.1f ns", v)
	}
	return fmt.Sprintf("%.0f ns", v)
}

func latLevels(m *membench.Result) string {
	var p []string
	for _, l := range m.Levels {
		p = append(p, fmt.Sprintf("%s %s %.1f ns", l.Label, membench.SizeLabel(l.Bytes), l.NS))
	}
	return strings.Join(p, " · ")
}

func memSub(m *membench.Result) string {
	s := fmt.Sprintf("%s buffer · %d threads", membench.SizeLabel(m.BufferBytes), m.Threads)
	if m.Pinned {
		s += " pinned to cores"
	}
	return s
}

// peakHint is "1.86× · 90% at 2 threads · 88% of 38.4 GB/s theoretical".
func peakHint(m *membench.Result) string {
	k := m.Read
	var p []string
	if k.PeakThreads > 0 {
		p = append(p, fmt.Sprintf("%s at %d thr", scalingX(k.Scaling), k.PeakThreads))
	}
	if k.SatThreads > 0 && len(m.Ladder) > 2 {
		p = append(p, fmt.Sprintf("90%% by %d thr", k.SatThreads))
	}
	if t := m.Theory; t != nil && t.EffPct > 0 {
		p = append(p, fmt.Sprintf("%.0f%% of theory", t.EffPct))
	}
	return strings.Join(p, " · ")
}

func theoryLine(t *membench.Theory) string {
	if t == nil {
		return ""
	}
	return fmt.Sprintf("theoretical %s = %d channel%s × %s-%d × %d bit (SMBIOS, %d DIMM)", gbps(t.GBps), t.Channels, plural(t.Channels), t.Type, t.MTs, t.Width, t.DIMMs)
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// writeDip notes a write/copy figure on all threads below one thread.
func writeDip(m *membench.Result) string {
	var p []string
	for _, k := range []*membench.BW{m.Write, m.Copy} {
		if k != nil && k.Multi > 0 && k.Single > 0 && k.Multi < 0.9*k.Single {
			p = append(p, fmt.Sprintf("%s on %d threads is %.0f%% of one thread", k.Kernel, m.Threads, k.Multi/k.Single*100))
		}
	}
	if len(p) == 0 {
		return ""
	}
	why := " (threads pinned, private buffers, window timing: the memory controller itself loses throughput under many concurrent writers)"
	if !m.Pinned {
		why = " (threads could not be pinned to cores here)"
	}
	return strings.Join(p, ", ") + why
}

func ladderTable(m *membench.Result) Table {
	t := Table{Headers: []string{"threads", "read", "write", "copy"}, Right: map[int]bool{1: true, 2: true, 3: true}}
	steps := m.Ladder
	if len(steps) == 0 && m.Read != nil { // reports from v0.2.11 have no ladder
		v := func(k *membench.BW, multi bool) float64 {
			if k == nil {
				return 0
			}
			if multi {
				return k.Multi
			}
			return k.Single
		}
		steps = []membench.Step{{Threads: 1, Read: v(m.Read, false), Write: v(m.Write, false), Copy: v(m.Copy, false)}}
		if m.Read.Multi > 0 {
			steps = append(steps, membench.Step{Threads: m.Threads, Read: v(m.Read, true), Write: v(m.Write, true), Copy: v(m.Copy, true)})
		}
	}
	for _, s := range steps {
		t.Rows = append(t.Rows, []string{strconv.Itoa(s.Threads), gbps(s.Read), gbps(s.Write), gbps(s.Copy)})
	}
	return t
}

func loadedTable(m *membench.Result) Table {
	t := Table{Headers: []string{"background load", "reads", "p50", "p95", "p99"}, Right: map[int]bool{1: true, 2: true, 3: true, 4: true}}
	for _, l := range m.Loaded {
		t.Rows = append(t.Rows, []string{fmt.Sprintf("%d%%", l.LoadPct), gbps(l.LoadGBps), nsf(l.P50), nsf(l.P95), nsf(l.P99)})
	}
	return t
}

var randNames = map[string]string{"read": "read", "write": "write (RMW)", "mix70": "mixed 70/30", "mix50": "mixed 50/50"}

func randomTable(m *membench.Result, withGB bool) Table {
	t := Table{Headers: []string{"random 64 B", "MLP 1", "MLP 4", "MLP 16"}, Right: map[int]bool{1: true, 2: true, 3: true}}
	idx := map[string]int{}
	for _, r := range m.Random {
		i, ok := idx[r.Mode]
		if !ok {
			i = len(t.Rows)
			idx[r.Mode] = i
			t.Rows = append(t.Rows, []string{nz(randNames[r.Mode], r.Mode), "—", "—", "—"})
		}
		c := map[int]int{1: 1, 4: 2, 16: 3}[r.MLP]
		if c == 0 {
			continue
		}
		cell := nsf(r.NS)
		if withGB {
			cell += " · " + gbps(r.GBps)
		}
		t.Rows[i][c] = cell
	}
	return t
}

func numaTable(n *membench.NUMA) Table {
	t := Table{Headers: []string{"CPU node → mem"}, Right: map[int]bool{}}
	for j, id := range n.MemNodes {
		t.Headers = append(t.Headers, fmt.Sprintf("node %d", id))
		t.Right[j+1] = true
	}
	for i, id := range n.CPUNodes {
		row := []string{fmt.Sprintf("node %d", id)}
		for j := range n.MemNodes {
			cell := "—"
			if i < len(n.BW) && j < len(n.BW[i]) && n.BW[i][j] > 0 {
				cell = gbps(n.BW[i][j])
				if n.Lat[i][j] > 0 {
					cell += " · " + nsf(n.Lat[i][j])
				}
			}
			row = append(row, cell)
		}
		t.Rows = append(t.Rows, row)
	}
	return t
}

func numaLine(n *membench.NUMA) string {
	switch {
	case n == nil:
		return ""
	case n.Nodes == 1:
		return "NUMA: 1 node"
	case n.Note != "":
		return fmt.Sprintf("NUMA: %d nodes · %s", n.Nodes, n.Note)
	}
	s := fmt.Sprintf("NUMA: %d nodes, read bandwidth (all cores of the CPU node) · latency (one core)", n.Nodes)
	if n.Placed != "" {
		s += ", pages placed by " + n.Placed
	}
	return s
}

func levelIcon(level string) int {
	switch level {
	case "none":
		return 2
	case "signs":
		return 1
	case "strong":
		return 0
	}
	return 1
}

func weightIcon(w int) string {
	switch {
	case w >= 4:
		return ui.Icon(0)
	case w >= 1:
		return ui.Icon(1)
	}
	return ui.Dim("·")
}

// touchLine summarizes the page-touch test.
func touchLine(t *membench.Touch) string {
	if t == nil {
		return ""
	}
	s := fmt.Sprintf("touched %s (%.0f%% of %s %s) in %.1f s: first touch %s (p50 %s, p99 %s per MiB), re-read %s (p99 %s per MiB)",
		membench.SizeLabel(t.Bytes), t.PctOfAvail, membench.SizeLabel(int64(t.Avail)), t.Limit, t.Seconds,
		gbps(t.FirstGBps), usf(t.FirstP50), usf(t.FirstP99), gbps(t.ReGBps), usf(t.ReP99))
	if t.ReBlocks > 0 && t.ReBlocks < t.Blocks {
		s += fmt.Sprintf("; re-read covered the oldest %d of %d MiB (the slow share is over that part)", t.ReBlocks, t.Blocks)
	}
	if t.Stopped != "" {
		s += "; stopped early: " + t.Stopped
	}
	return s
}

func usf(v float64) string {
	if v >= 1000 {
		return fmt.Sprintf("%.1f ms", v/1000)
	}
	return fmt.Sprintf("%.0f µs", v)
}

func shareLine(s *membench.Share) string {
	if s == nil || s.UniqUS <= 0 {
		return ""
	}
	return fmt.Sprintf("page sharing: rewriting %s of identical pages %s per MiB vs unique %s (%.2f×) after %.1f s", membench.SizeLabel(s.Bytes), usf(s.SameUS), usf(s.UniqUS), s.Ratio, s.PauseSec)
}

func oversellHint(o *membench.Oversell) string {
	var p []string
	if o.Level == "n/a" && o.Note != "" {
		n, _, _ := strings.Cut(o.Note, ":")
		p = append(p, n)
	}
	if t := o.Touch; t != nil {
		p = append(p, fmt.Sprintf("%.1f%% of %s slow", o.SlowPct, membench.SizeLabel(t.Bytes)))
	}
	if b := o.Balloon; b != nil {
		if b.InflatedBytes > 0 {
			p = append(p, "balloon +"+membench.SizeLabel(b.InflatedBytes))
		} else {
			p = append(p, "balloon idle")
		}
	}
	return strings.Join(p, " · ")
}

// memTables is the plain-text / markdown Memory section.
func (r *Report) memTables() []Table {
	m := r.Mem
	if m == nil {
		return nil
	}
	t := Table{Title: "Memory · bandwidth · " + memSub(m), Headers: []string{"kernel", "1 thread", fmt.Sprintf("%d threads", m.Threads), "peak", "scaling", "cv"}, Right: map[int]bool{1: true, 2: true, 3: true, 4: true, 5: true}}
	for _, k := range memKernels(m) {
		peak := gbps(k.Peak)
		if k.PeakThreads > 0 {
			peak += fmt.Sprintf(" @%d", k.PeakThreads)
		}
		t.Rows = append(t.Rows, []string{k.Kernel, gbps(k.Single), gbps(k.Multi), peak, scalingX(k.Scaling), pct(k.CV)})
	}
	notes := []string{memNote}
	if m.Error != "" {
		notes = append([]string{"error: " + m.Error}, notes...)
	}
	if s := theoryLine(m.Theory); s != "" {
		if m.Theory.EffPct > 0 {
			s += fmt.Sprintf(", peak read = %.0f%% of it", m.Theory.EffPct)
		}
		notes = append(notes, s)
	}
	if s := writeDip(m); s != "" {
		notes = append(notes, s)
	}
	if m.StealPct >= 1 {
		notes = append(notes, fmt.Sprintf("CPU steal %.1f%% during the memory test", m.StealPct))
	}
	notes = append(notes, m.Warnings...)
	t.Note = strings.Join(notes, " · ")
	if len(t.Rows) == 0 && m.Error != "" {
		t.Rows = [][]string{{"error", m.Error}}
	}
	out := []Table{t}
	if len(m.Ladder) > 2 {
		lt := ladderTable(m)
		lt.Title = "Memory · thread ladder"
		out = append(out, lt)
	}
	if len(m.Levels) > 0 {
		lt := Table{Title: "Memory · latency", Headers: []string{"level", "size", "mean", "p50", "p95", "p99"}, Right: map[int]bool{1: true, 2: true, 3: true, 4: true, 5: true}}
		for _, l := range m.Levels {
			row := []string{l.Label, membench.SizeLabel(l.Bytes), nsf(l.NS), "", "", ""}
			if l.Label == "RAM" && m.LatDist != nil {
				row[3], row[4], row[5] = nsf(m.LatDist.P50), nsf(m.LatDist.P95), nsf(m.LatDist.P99)
			}
			lt.Rows = append(lt.Rows, row)
		}
		if m.LatDist != nil {
			lt.Note = fmt.Sprintf("percentiles over samples of %d dependent loads", m.LatDist.Batch)
		}
		out = append(out, lt)
	}
	if len(m.Loaded) > 0 {
		lt := loadedTable(m)
		lt.Title = "Memory · loaded latency"
		lt.Note = fmt.Sprintf("RAM latency on one core while %d other pinned threads stream reads at a share of their flat-out bandwidth", m.Threads-1)
		out = append(out, lt)
	}
	if len(m.Random) > 0 {
		rt := randomTable(m, true)
		rt.Title = "Memory · random access"
		rt.Note = "one thread, ns per access and GB/s of 64-byte lines; MLP = independent chains in flight; write = load + store into the same line"
		out = append(out, rt)
	}
	if n := m.NUMA; n != nil {
		if len(n.BW) > 0 {
			nt := numaTable(n)
			nt.Title = "Memory · NUMA"
			nt.Note = numaLine(n)
			out = append(out, nt)
		} else {
			out = append(out, KV("Memory · NUMA", "nodes", numaLine(n)))
		}
	}
	if o := m.Oversell; o != nil {
		ot := Table{Title: "Memory · RAM oversell", Headers: []string{"check", "result"}}
		ot.Rows = append(ot.Rows, []string{"verdict", fmt.Sprintf("%s (score %d)", o.Label(), o.Score)})
		if o.Touch != nil {
			ot.Rows = append(ot.Rows, []string{"answered slowly", fmt.Sprintf("~%.1f%% of the touched memory", o.SlowPct)})
			ot.Rows = append(ot.Rows, []string{"touch test", touchLine(o.Touch)})
		}
		if s := shareLine(o.Share); s != "" {
			ot.Rows = append(ot.Rows, []string{"page sharing", strings.TrimPrefix(s, "page sharing: ")})
		}
		if b := o.Balloon; b != nil {
			s := b.Driver
			if len(b.Features) > 0 {
				s += " (" + strings.Join(b.Features, ", ") + ")"
			}
			if b.InflatedBytes > 0 {
				s += ", inflated " + membench.SizeLabel(b.InflatedBytes)
			}
			ot.Rows = append(ot.Rows, []string{"balloon", s})
		} else if o.Level != "n/a" || o.Touch != nil {
			ot.Rows = append(ot.Rows, []string{"balloon", "none"})
		}
		if o.Claimed > 0 && o.MemTotal > 0 {
			ot.Rows = append(ot.Rows, []string{"RAM seen / installed", fmt.Sprintf("%s / %s (%s)", bytesFmt(o.MemTotal), bytesFmt(o.Claimed), o.ClaimedSrc)})
		}
		if o.Touch != nil {
			ot.Rows = append(ot.Rows, []string{"CPU steal", pct(o.StealPct)})
		}
		for _, s := range o.Signals {
			ot.Rows = append(ot.Rows, []string{fmt.Sprintf("signal (+%d)", s.Weight), s.Text})
		}
		notes := []string{oversellNote}
		if o.Note != "" {
			notes = append([]string{o.Note}, notes...)
		}
		ot.Note = strings.Join(notes, " · ")
		out = append(out, ot)
	}
	return out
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
		if k.Peak > 0 && len(m.Ladder) > 1 {
			f := logFrac(k.Peak, 4, 120)
			lv := ui.LevelOf(f)
			if m.Threads >= 4 && k.Scaling < 1.3 {
				lv = 1
			}
			mt = append(mt, metric{"Read peak", f, gbps(k.Peak), lv, peakHint(m)})
		}
	}
	if m.LatencyNS > 0 {
		f := 1 - logFrac(m.LatencyNS, 70, 400)
		hint := "random access, " + membench.SizeLabel(levelBytes(m, "RAM"))
		if d := m.LatDist; d != nil {
			hint = fmt.Sprintf("p50 %s · p99 %s", nsf(d.P50), nsf(d.P99))
		}
		mt = append(mt, metric{"Latency", f, fmt.Sprintf("%.0f ns", m.LatencyNS), ui.LevelOf(f), hint})
	}
	if o := m.Oversell; o != nil {
		f := map[string]float64{"none": 1, "signs": 0.5, "strong": 0.15}[o.Level]
		mt = append(mt, metric{"Oversell", f, o.Label(), levelIcon(o.Level), oversellHint(o)})
	}
	var body []string
	if len(mt) > 0 {
		body = metrics(mt, iw)
	}
	if lt := ladderTable(m); len(lt.Rows) > 0 {
		body = append(body, "")
		body = append(body, grid(lt, iw)...)
	}
	if len(m.Loaded) > 0 {
		body = append(body, "")
		body = append(body, grid(loadedTable(m), iw)...)
	}
	if len(m.Random) > 0 {
		body = append(body, "")
		body = append(body, grid(randomTable(m, false), iw)...)
	}
	if n := m.NUMA; n != nil && len(n.BW) > 0 {
		body = append(body, "")
		body = append(body, grid(numaTable(n), iw)...)
	}
	if o := m.Oversell; o != nil {
		var lines []string
		for _, s := range o.Signals {
			lines = append(lines, weightIcon(s.Weight)+" "+ui.Text(s.Text))
		}
		if len(lines) > 0 {
			body = append(body, "")
			for _, l := range lines {
				body = append(body, ui.Truncate(l, iw))
			}
		}
	}
	var notes []string
	if m.Error != "" {
		notes = append(notes, "error: "+m.Error)
	}
	if len(m.Levels) > 0 {
		notes = append(notes, "latency "+latLevels(m))
	}
	if n := m.NUMA; n != nil {
		notes = append(notes, numaLine(n))
	}
	if s := theoryLine(m.Theory); s != "" {
		notes = append(notes, s)
	}
	if s := writeDip(m); s != "" {
		notes = append(notes, s)
	}
	if o := m.Oversell; o != nil {
		if s := touchLine(o.Touch); s != "" {
			notes = append(notes, s)
		}
		if s := shareLine(o.Share); s != "" {
			notes = append(notes, s)
		}
	}
	notes = append(notes, m.Warnings...)
	notes = append(notes, memNoteShort)
	if m.Oversell != nil && m.Oversell.Level != "n/a" {
		notes = append(notes, oversellNoteShort)
	}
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
