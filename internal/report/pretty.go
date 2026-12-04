package report

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/PalMeany/tested-cli/internal/app"
	"github.com/PalMeany/tested-cli/internal/cpubench"
	"github.com/PalMeany/tested-cli/internal/ipcheck"
	"github.com/PalMeany/tested-cli/internal/ui"
)

// This file is the "fancy" terminal layout: rounded boxes with embedded titles,
// health bars, sparklines and the final grade card. Plain mode (pipes, --plain)
// keeps using Table.Text from render.go.

// Header is the gradient title line plus a thin rule.
func Header(version, profile, extra string, w int) string {
	left := "  " + ui.Brand("tested-cli") + " " + ui.Key(version)
	meta := ui.Dim("·") + " " + ui.Key("profile") + " " + ui.Value(profile)
	if extra != "" {
		meta += " " + ui.Dim("· "+extra)
	}
	repo := ui.Dim(strings.TrimPrefix(app.Repo, "https://"))
	line := left + "  " + meta
	if gap := w - ui.VisibleLen(line) - ui.VisibleLen(repo) - 2; gap >= 2 {
		line += strings.Repeat(" ", gap) + repo
	}
	rule := ui.Brand(strings.Repeat("━", w))
	if !ui.Color {
		rule = ui.Dim(strings.Repeat("━", w))
	}
	return "\n" + line + "\n" + rule + "\n"
}

func title(icon, name, sub string) string {
	t := ui.Accent(icon) + " " + ui.Bold(name)
	if sub != "" {
		t += ui.Dim(" · " + sub)
	}
	return t
}

func (r *Report) badge(area string) string {
	for _, b := range r.Verdict {
		if b.Area == area {
			return ui.GradeBadge(b.Grade)
		}
	}
	return ""
}

// HostCard is the box under the header: CPU, RAM, disk, IP, geo, AS, OS, virtualization.
func (r *Report) HostCard(q *ipcheck.Geo, w int) string {
	s := r.System
	if s == nil {
		return ""
	}
	iw := w - 4
	cores := fmt.Sprintf("%d cores / %d threads", s.Cores, s.Threads)
	if mhz := firstNZ(s.MaxMHz, s.CurMHz, s.BaseMHz); mhz > 0 {
		cores += fmt.Sprintf(" · %.0f MHz", mhz)
	}
	ram := bytesFmt(s.RAMBytes)
	if s.RAMAvailable > 0 {
		ram += " (" + bytesFmt(s.RAMAvailable) + " free)"
	}
	swap := bytesFmt(s.SwapBytes)
	disk := ""
	if s.DiskBytes > 0 {
		disk = bytesFmt(s.DiskBytes) + " (" + bytesFmt(s.DiskFree) + " free)"
	}
	virt := s.Virt
	if s.VirtDetail != "" {
		virt += " · " + s.VirtDetail
	}
	ip, geo, as := "", "", ""
	if q != nil && q.Error == "" {
		ip = q.IP
		geo = strings.Trim(strings.Join([]string{q.City, q.Country}, ", "), ", ")
		if q.ASN > 0 {
			as = fmt.Sprintf("AS%d %s", q.ASN, q.Org)
		} else {
			as = q.Org
		}
	}
	stack := []string{}
	if s.TCPCC != "" {
		stack = append(stack, strings.Trim(s.TCPCC+" / "+s.Qdisc, " /"))
	}
	stack = append(stack, "IPv4 "+mark(s.IPv4)+"  IPv6 "+mark(s.IPv6))
	osk := s.OS
	if s.Kernel != "" {
		osk += " · " + s.Kernel
	}
	osk += " (" + s.Arch + ")"
	left := [][2]string{{"CPU", s.CPUModel}, {"Cores", cores}, {"RAM", ram}, {"Swap", swap}, {"Disk", disk}, {"Virt", virt}}
	right := [][2]string{{"IP", ip}, {"Geo", geo}, {"AS", as}, {"OS", osk}, {"Net", strings.Join(stack, " · ")}}
	var body []string
	if iw >= 72 {
		half := (iw - 2) / 2
		lw := iw - half - 2
		for i := 0; i < len(left) || i < len(right); i++ {
			var a, b string
			if i < len(left) {
				a = kvLine(left[i], 6, lw)
			}
			if i < len(right) {
				b = kvLine(right[i], 4, half)
			}
			if ui.Strip(a) == "" && ui.Strip(b) == "" {
				continue
			}
			body = append(body, ui.Pad(a, lw)+"  "+b)
		}
	} else {
		for _, kv := range append(left, right...) {
			if kv[1] != "" {
				body = append(body, kvLine(kv, 6, iw))
			}
		}
	}
	if s.UptimeSec > 0 || s.LoadAvg != "" {
		body = append(body, ui.Dim(strings.TrimPrefix(fmt.Sprintf("%s · uptime %s · load %s", nz(s.Hostname, "host"), durIf(s.UptimeSec), s.LoadAvg), " · ")))
	}
	return ui.Box(title("▸", "Host", ""), "", body, w)
}

func mark(b bool) string {
	if b {
		return ui.Green("✓")
	}
	return ui.Dim("✗")
}

func firstNZ(xs ...float64) float64 {
	for _, x := range xs {
		if x > 0 {
			return x
		}
	}
	return 0
}

// kvLine renders "key  value" with a muted key column of width kw, cut to w.
func kvLine(kv [2]string, kw, w int) string {
	if kv[1] == "" {
		return ""
	}
	return ui.Truncate(ui.Key(ui.Pad(kv[0], kw))+" "+ui.Value(kv[1]), w)
}

// metric is one "label ▰▰▰▱▱ value ✓ hint" row.
type metric struct {
	label string
	frac  float64
	value string
	level int
	hint  string
}

func metrics(rows []metric, iw int) []string {
	lw := 0
	for _, m := range rows {
		lw = max(lw, ui.VisibleLen(m.label))
	}
	vw := 0
	for _, m := range rows {
		vw = max(vw, ui.VisibleLen(m.value))
	}
	bw := iw - lw - vw - 6 - 30
	bw = min(max(bw, 8), 24)
	var out []string
	for _, m := range rows {
		l := ui.Key(ui.Pad(m.label, lw)) + "  " + ui.Bar(m.frac, bw) + "  " + ui.PadLeft(ui.Value(m.value), vw) + " " + ui.Icon(m.level)
		if m.hint != "" {
			l += "  " + ui.Dim(m.hint)
		}
		out = append(out, ui.Truncate(l, iw))
	}
	return out
}

func logFrac(v, lo, hi float64) float64 {
	if v <= 0 {
		return 0
	}
	return clamp01((math.Log(v) - math.Log(lo)) / (math.Log(hi) - math.Log(lo)))
}

func linFrac(v, lo, hi float64) float64 { return clamp01((v - lo) / (hi - lo)) }

func clamp01(x float64) float64 { return math.Max(0, math.Min(1, x)) }

// grid renders a Table inside a box: muted header, key-colored first column,
// right-aligned numbers, shrinking the widest text column to fit iw.
func grid(t Table, iw int) []string {
	if len(t.Rows) == 0 {
		return nil
	}
	cols := len(t.Headers)
	for _, r := range t.Rows {
		cols = max(cols, len(r))
	}
	wd := make([]int, cols)
	for _, r := range append([][]string{t.Headers}, t.Rows...) {
		for i, c := range r {
			wd[i] = max(wd[i], ui.VisibleLen(c))
		}
	}
	total := func() int {
		s := 2 * (cols - 1)
		for _, x := range wd {
			s += x
		}
		return s
	}
	for total() > iw {
		bi := -1
		for i := range wd {
			if !t.Right[i] && wd[i] > 6 && (bi < 0 || wd[i] >= wd[bi]) {
				bi = i
			}
		}
		if bi < 0 {
			break
		}
		wd[bi] -= total() - iw
		if wd[bi] < 6 {
			wd[bi] = 6
		}
	}
	line := func(r []string, head bool) string {
		var b strings.Builder
		for i := 0; i < cols; i++ {
			c := ""
			if i < len(r) {
				c = r[i]
			}
			c = ui.Truncate(c, wd[i])
			switch {
			case head:
				c = ui.Dim(c)
			case i == 0:
				c = ui.Key(c)
			default:
				c = ui.Text(c)
			}
			if t.Right[i] {
				b.WriteString(ui.PadLeft(c, wd[i]))
			} else {
				b.WriteString(ui.Pad(c, wd[i]))
			}
			if i < cols-1 {
				b.WriteString("  ")
			}
		}
		return strings.TrimRight(b.String(), " ")
	}
	var out []string
	if len(t.Headers) > 0 {
		out = append(out, line(t.Headers, true))
	}
	for _, r := range t.Rows {
		out = append(out, line(r, false))
	}
	if t.Note != "" {
		out = append(out, wrapDim(t.Note, iw)...)
	}
	return out
}

// wrapDim word-wraps muted text to w columns.
func wrapDim(s string, w int) []string {
	var out []string
	line := ""
	for _, word := range strings.Fields(s) {
		if line != "" && ui.VisibleLen(line)+1+ui.VisibleLen(word) > w {
			out = append(out, ui.Dim(line))
			line = ""
		}
		if line != "" {
			line += " "
		}
		line += word
	}
	if line != "" {
		out = append(out, ui.Dim(line))
	}
	return out
}

func section(s string) string { return ui.Accent("┄ ") + ui.Key(s) }

// Pretty renders the given sections ("cpu", "disk", "net", "ip", "dpi", "long") as boxes.
func (r *Report) Pretty(w int, keys ...string) string {
	return r.PrettyVerbose(w, false, keys...)
}

// PrettyVerbose renders the given sections as boxes, expanding verbose details when requested.
func (r *Report) PrettyVerbose(w int, verbose bool, keys ...string) string {
	var b strings.Builder
	for _, k := range keys {
		var box string
		switch k {
		case "cpu":
			box = r.cpuBox(w, verbose)
		case "disk":
			box = r.diskBox(w)
		case "net":
			box = r.netBox(w)
		case "ip":
			box = r.ipBox(w)
		case "dpi":
			box = r.dpiBox(w)
		case "long":
			box = r.longBox(w)
		}
		if box != "" {
			b.WriteString("\n" + box)
		}
	}
	return b.String()
}

func (r *Report) cpuBox(w int, verbose bool) string {
	c := r.CPU
	if c == nil {
		return ""
	}
	iw := w - 4
	b := GradeCPU(c)
	mt := []metric{
		{"Single-core", logFrac(c.ScoreSingle, 250, 2500), fmt.Sprintf("%.0f pts", c.ScoreSingle), ui.LevelOf(logFrac(c.ScoreSingle, 250, 2500)), "1000 = one EPYC Milan vCPU"},
	}
	if c.Threads > 1 {
		per := c.ScoreMulti / float64(c.Threads)
		mt = append(mt, metric{"Multi-core", logFrac(per, 250, 2500), fmt.Sprintf("%.0f pts", c.ScoreMulti), ui.LevelOf(logFrac(per, 250, 2500)), fmt.Sprintf("%d threads", c.Threads)})
		sc := linFrac(c.Scaling, 40, 95)
		mt = append(mt, metric{"Scaling", sc, fmt.Sprintf("%.0f%%", c.Scaling), ui.LevelOf(sc), "multi ÷ (single × threads)"})
	}
	st := 1 - linFrac(c.StealAvg, 0, 10)
	lv := 2
	if c.StealAvg >= 3 || c.StealMax >= 10 {
		lv = 0
	} else if c.StealAvg >= 1 || c.StealMax >= 5 {
		lv = 1
	}
	mt = append(mt, metric{"Steal", st, fmt.Sprintf("%.2f%%", c.StealAvg), lv, fmt.Sprintf("avg · peak %.2f%%", c.StealMax)})
	if s := c.Sustained; s != nil {
		f := 1 - linFrac(s.DropPct, 0, 25)
		mt = append(mt, metric{"Sustained", f, fmt.Sprintf("−%.1f%%", s.DropPct), ui.LevelOf(f), fmt.Sprintf("%.0fs ", s.Seconds) + ui.SparkGradient(rates(s.Samples), 22)})
	}
	body := metrics(mt, iw)
	t := Table{Headers: []string{"kernel", "1 thread", fmt.Sprintf("%d threads", c.Threads), "scaling", "steal", "cv"}, Right: map[int]bool{1: true, 2: true, 3: true, 4: true, 5: true}}
	for i, s := range c.Single {
		row := []string{s.Workload, fmt.Sprintf("%s %s", f0(s.Rate), s.Unit)}
		if i < len(c.Multi) {
			m := c.Multi[i]
			sc := ""
			if s.Rate > 0 {
				sc = pct(m.Rate / (s.Rate * float64(c.Threads)) * 100)
			}
			row = append(row, fmt.Sprintf("%s %s", f0(m.Rate), m.Unit), sc, pct(m.StealPct), pct(m.CV))
		}
		t.Rows = append(t.Rows, row)
	}
	showPerCore := len(c.CoreFreqs) > 0 && (len(c.CoreFreqs) <= 16 || verbose)
	if !showPerCore {
		if c.LoadStartMHz > 0 && c.LoadEndMHz > 0 {
			t.Note = fmt.Sprintf("frequency %.0f → %.0f MHz (%s)", c.LoadStartMHz, c.LoadEndMHz, freqDropLabel(c.FreqDropPct))
		} else if c.IdleMHz > 0 && c.LoadMHz > 0 {
			t.Note = fmt.Sprintf("frequency %.0f → %.0f MHz under load", c.IdleMHz, c.LoadMHz)
		}
		if len(c.CoreFreqs) > 16 {
			if t.Note != "" {
				t.Note += " · "
			}
			t.Note += fmt.Sprintf("%d cores (--verbose for per-core)", len(c.CoreFreqs))
		}
	}
	body = append(body, "")
	body = append(body, grid(t, iw)...)
	if showPerCore {
		body = append(body, "")
		body = append(body, coreFreqLines(c.CoreFreqs, c.LoadStartMHz, c.LoadEndMHz, c.FreqDropPct, iw)...)
	}
	body = append(body, reasons(b)...)
	return ui.Box(title("◆", "CPU", "oversell & performance"), r.badge("CPU"), body, w)
}

func freqDropLabel(drop float64) string {
	if drop >= 3 {
		return fmt.Sprintf("−%.1f%% drop", drop)
	}
	return "stable"
}

func coreFreqLines(fs []cpubench.CoreFreq, avgStart, avgEnd, dropPct float64, iw int) []string {
	if len(fs) == 0 {
		return nil
	}
	labW, startW, endW := 3, 4, 4
	for _, cf := range fs {
		if l := len(fmt.Sprintf("c%d:", cf.Core)); l > labW {
			labW = l
		}
		if cf.StartMHz >= 10000 {
			startW = 5
		}
		if cf.EndMHz >= 10000 {
			endW = 5
		}
	}
	fmtVal := func(v float64, width int) string {
		if v <= 0 {
			return fmt.Sprintf("%*s", width, "—")
		}
		return fmt.Sprintf("%*.0f", width, v)
	}
	cells := make([]string, len(fs))
	cellW := 0
	for i, cf := range fs {
		lab := fmt.Sprintf("%-*s", labW, fmt.Sprintf("c%d:", cf.Core))
		endStr := fmtVal(cf.EndMHz, endW)
		styledEnd := ui.Value(endStr)
		if cf.StartMHz > 0 && cf.EndMHz > 0 {
			d := (cf.StartMHz - cf.EndMHz) / cf.StartMHz * 100
			if d >= 10 {
				styledEnd = ui.Red(endStr)
			} else if d >= 3 {
				styledEnd = ui.Yellow(endStr)
			}
		}
		cell := ui.Key(lab) + " " + ui.Text(fmtVal(cf.StartMHz, startW)) + ui.Dim(" -> ") + styledEnd
		cells[i] = cell
		if l := ui.VisibleLen(cell); l > cellW {
			cellW = l
		}
	}
	cols, gap := 4, 3
	switch {
	case 2+4*cellW+3*3 <= iw:
		cols, gap = 4, 3
	case 2+4*cellW+3*2 <= iw:
		cols, gap = 4, 2
	default:
		gap = 2
		cols = max(1, (iw-2+gap)/(cellW+gap))
		if cols > 4 {
			cols = 4
		}
	}
	sep := strings.Repeat(" ", gap)
	hdr := ui.Dim("frequency (MHz, stress start -> end)")
	if avgStart > 0 && avgEnd > 0 {
		lbl := freqDropLabel(dropPct)
		var styledLbl string
		switch {
		case dropPct >= 10:
			styledLbl = ui.Red(lbl)
		case dropPct >= 3:
			styledLbl = ui.Yellow(lbl)
		default:
			styledLbl = ui.Green(lbl)
		}
		hdr = ui.Dim(fmt.Sprintf("frequency (MHz, stress start -> end · avg %.0f -> %.0f, ", avgStart, avgEnd)) + styledLbl + ui.Dim(")")
	}
	out := []string{ui.Truncate(hdr, iw)}
	for i := 0; i < len(cells); i += cols {
		var row strings.Builder
		row.WriteString("  ")
		for j := i; j < i+cols && j < len(cells); j++ {
			if j > i {
				row.WriteString(sep)
			}
			row.WriteString(cells[j])
		}
		out = append(out, ui.Truncate(row.String(), iw))
	}
	return out
}

func reasons(b Badge) []string {
	if len(b.Reasons) == 0 {
		return nil
	}
	lv := ui.LevelOfGrade(b.Grade)
	if lv == 2 {
		lv = 1
	}
	return []string{ui.Icon(lv) + " " + ui.Dim(strings.Join(b.Reasons, " · "))}
}

func (r *Report) diskBox(w int) string {
	d := r.Disk
	if d == nil {
		return ""
	}
	iw := w - 4
	var mt []metric
	add := func(label string, ph *diskPhase, iops bool, lo, hi float64) {
		if ph == nil || ph.Error != "" {
			return
		}
		v, val := ph.MBps, mbfmt(ph.MBps)
		if iops {
			v, val = ph.IOPS, kfmt(ph.IOPS)+" IOPS"
		}
		f := logFrac(v, lo, hi)
		mt = append(mt, metric{label, f, val, ui.LevelOf(f), "p99 " + us(ph.LatP99)})
	}
	add("4K read QD16", d.RandRead, true, 1000, 100000)
	add("4K write QD16", d.RandWrite, true, 500, 60000)
	add("4K read QD1", d.RandRead1, true, 500, 20000)
	add("Seq read", d.SeqRead, false, 80, 5000)
	add("Seq write", d.SeqWrite, false, 50, 3000)
	if len(d.WriteCurve) > 1 && d.BurstMBps > 0 {
		f := clamp01(d.SustMBps / d.BurstMBps)
		lv := 2
		if f < 0.5 {
			lv = 0
		} else if f < 0.8 {
			lv = 1
		}
		mt = append(mt, metric{"Write curve", f, fmt.Sprintf("%.0f MB/s", d.SustMBps), lv, ui.SparkGradient(d.WriteCurve, 24) + " " + fmt.Sprintf("burst %.0f → sustained", d.BurstMBps)})
	}
	var body []string
	if len(mt) > 0 {
		body = metrics(mt, iw)
	}
	t := Table{Headers: []string{"test", "IOPS", "MB/s", "p50", "p95", "p99"}, Right: map[int]bool{1: true, 2: true, 3: true, 4: true, 5: true}}
	for _, p := range [][2]any{{"seq write 1M", d.SeqWrite}, {"seq read 1M ×4", d.SeqRead}, {"4K rand read QD1", d.RandRead1}, {"4K rand read QD16", d.RandRead}, {"4K rand write QD1", d.RandWrite1}, {"4K rand write QD16", d.RandWrite}} {
		ph, _ := p[1].(*diskPhase)
		if ph == nil {
			continue
		}
		name := p[0].(string)
		if ph.Error != "" {
			name += " (" + ph.Error + ")"
		}
		t.Rows = append(t.Rows, []string{name, f0(ph.IOPS), f1(ph.MBps), us(ph.LatP50), us(ph.LatP95), us(ph.LatP99)})
	}
	var notes []string
	if d.Error != "" {
		notes = append(notes, "error: "+d.Error)
	}
	notes = append(notes, d.Warnings...)
	t.Note = strings.Join(notes, " · ")
	if len(t.Rows) > 0 {
		body = append(body, "")
		body = append(body, grid(t, iw)...)
	} else if t.Note != "" {
		body = append(body, wrapDim(t.Note, iw)...)
	}
	body = append(body, reasons(GradeDisk(d))...)
	sub := fmt.Sprintf("%s · %s · %s · %s file", d.Dir, nz(d.FS, "?"), d.Mode, bytesFmt(uint64(d.FileBytes)))
	return ui.Box(title("▤", "Disk", sub), r.badge("Disk"), body, w)
}

func (r *Report) netBox(w int) string {
	n := r.Net
	if n == nil {
		return ""
	}
	iw := w - 4
	b := GradeNet(n)
	fd, fu := logFrac(n.BestDL, 20, 2000), logFrac(n.BestUL, 20, 2000)
	fb := 1 - linFrac(n.BloatMs, 0, 150)
	mt := []metric{
		{"Download", fd, mbps(n.BestDL), ui.LevelOf(fd), "best mirror"},
		{"Upload", fu, mbps(n.BestUL), ui.LevelOf(fu), ""},
		{"Bufferbloat", fb, fmt.Sprintf("+%.0f ms", n.BloatMs), ui.LevelOfGrade(n.BloatGrade), "grade " + nz(n.BloatGrade, "?") + " · RTT under load"},
	}
	body := metrics(mt, iw)
	body = append(body, "", section("mirrors"))
	type sp struct{ dl, ul string }
	speeds := map[string]*sp{}
	var notes []string
	for _, s := range n.Speeds {
		x := speeds[s.ID]
		if x == nil {
			x = &sp{}
			speeds[s.ID] = x
		}
		v := ""
		switch {
		case s.Error != "" && s.Mbps == 0:
			v = ui.Red("err")
			notes = append(notes, s.ID+": "+s.Error)
		default:
			v = ui.Value(f0(s.Mbps))
			if s.Note != "" {
				v += ui.Dim("*")
				notes = append(notes, s.ID+": "+s.Note)
			}
		}
		if s.Dir == "upload" {
			x.ul = v
		} else {
			x.dl = v
		}
	}
	pings := append([]pingRow(nil), toPingRows(n)...)
	sort.SliceStable(pings, func(i, j int) bool {
		a, b := pings[i], pings[j]
		if (a.p.Recv == 0) != (b.p.Recv == 0) {
			return b.p.Recv == 0
		}
		return a.p.P50 < b.p.P50
	})
	wide := iw >= 84
	sparkW := 10
	if iw < 70 {
		sparkW = 6
	}
	hdr := []string{"", "location", "ping", "", "loss", "↓ Mbps", "↑ Mbps"}
	right := map[int]bool{2: true, 4: true, 5: true, 6: true}
	if wide {
		hdr = []string{"", "location", "ping", "", "jitter", "loss", "↓ Mbps", "↑ Mbps"}
		right = map[int]bool{2: true, 4: true, 5: true, 6: true, 7: true}
	}
	rows := [][]string{}
	for _, pr := range pings {
		p := pr.p
		cc := ui.Chip(fmt.Sprintf("%-2s", nz(strings.ReplaceAll(p.CC, "-", ""), "··")))
		loc := ui.Text(p.City) + ui.Dim(" "+p.ID)
		pingCell, spark := "", ""
		loss := ui.Dim("0%")
		if p.Recv == 0 {
			pingCell = ui.Red(nz(shortE(p.Error), "down"))
			loss = ui.Red("100%")
		} else {
			pingCell = ui.Value(ms(p.P50))
			spark = ui.Spark(p.Samples, sparkW, true)
			if p.LossPct > 0 {
				loss = ui.Yellow(fmt.Sprintf("%.0f%%", p.LossPct))
				if p.LossPct >= 5 {
					loss = ui.Red(fmt.Sprintf("%.0f%%", p.LossPct))
				}
			}
		}
		dl, ul := "", ""
		if x := speeds[p.ID]; x != nil {
			dl, ul = x.dl, x.ul
			delete(speeds, p.ID)
		}
		row := []string{cc, loc, pingCell, spark}
		if wide {
			row = append(row, ui.Text(ms(p.Jitter)))
		}
		row = append(row, loss, dl, ul)
		rows = append(rows, row)
	}
	body = append(body, rawGrid(hdr, rows, right, iw)...)
	if len(notes) > 0 {
		body = append(body, wrapDim("* "+strings.Join(notes, " · "), iw)...)
	}
	body = append(body, wrapDim(fmt.Sprintf("TCP connect RTT · %d streams per test · sparkline = RTT samples, green = low", streams(n)), iw)...)
	body = append(body, reasons(b)...)
	return ui.Box(title("⇅", "Network", "mirrors & latency"), r.badge("Net"), body, w)
}

type pingRow struct{ p pingT }

func toPingRows(n *netResult) []pingRow {
	out := make([]pingRow, len(n.Pings))
	for i, p := range n.Pings {
		out[i] = pingRow{p}
	}
	return out
}

func shortE(s string) string {
	if i := strings.LastIndex(s, ": "); i >= 0 {
		s = s[i+2:]
	}
	if len(s) > 14 {
		s = s[:14]
	}
	return s
}

// rawGrid aligns pre-styled cells (no extra coloring), shrinking column 1 if needed.
func rawGrid(hdr []string, rows [][]string, right map[int]bool, iw int) []string {
	cols := len(hdr)
	wd := make([]int, cols)
	for _, r := range append([][]string{hdr}, rows...) {
		for i, c := range r {
			if i < cols {
				wd[i] = max(wd[i], ui.VisibleLen(c))
			}
		}
	}
	tot := 2 * (cols - 1)
	for _, x := range wd {
		tot += x
	}
	if tot > iw && cols > 1 {
		wd[1] = max(8, wd[1]-(tot-iw))
	}
	line := func(r []string, head bool) string {
		var b strings.Builder
		for i := 0; i < cols; i++ {
			c := ""
			if i < len(r) {
				c = ui.Truncate(r[i], wd[i])
			}
			if head {
				c = ui.Dim(c)
			}
			if right[i] {
				b.WriteString(ui.PadLeft(c, wd[i]))
			} else {
				b.WriteString(ui.Pad(c, wd[i]))
			}
			if i < cols-1 {
				b.WriteString("  ")
			}
		}
		return strings.TrimRight(b.String(), " ")
	}
	out := []string{line(hdr, true)}
	for _, r := range rows {
		out = append(out, line(r, false))
	}
	return out
}

func (r *Report) ipBox(w int) string {
	ip := r.IP
	if ip == nil {
		return ""
	}
	iw := w - 4
	f := float64(ip.Score) / 100
	lv := ui.LevelOfGrade(GradeIP(ip).Grade)
	hint := ""
	if len(ip.Notes) > 0 {
		hint = ip.Notes[0]
	}
	body := metrics([]metric{{"Cleanliness", f, fmt.Sprintf("%d/100", ip.Score), lv, hint}}, iw)
	flags := strings.Join(ip.Flags, ", ")
	if ip.Hosting {
		flags = strings.TrimPrefix(flags+", hosting/datacenter", ", ")
	}
	cc := ip.Country
	if ip.Mismatch {
		cc += "  " + ui.Yellow("databases disagree: "+countriesStr(ip.Countries))
	}
	asn := ""
	if ip.ASN > 0 {
		asn = fmt.Sprintf("AS%d %s", ip.ASN, ip.Org)
	}
	body = append(body, "")
	for _, kv := range [][2]string{{"IPv4", ip.IPv4}, {"IPv6", ip.IPv6}, {"ASN", asn}, {"rDNS", ip.RDNS}, {"Country", cc}, {"Flags", nz(flags, "none")}} {
		if kv[1] != "" {
			body = append(body, kvLine(kv, 8, iw))
		}
	}
	if len(ip.Geo) > 0 {
		body = append(body, "", section("geolocation databases"))
		g := Table{Headers: []string{"source", "country", "city", "asn", "type"}}
		for _, x := range ip.Geo {
			if x.Error != "" {
				g.Rows = append(g.Rows, []string{x.Source, "—", x.Error, "", ""})
				continue
			}
			c := x.Country
			if ip.Country != "" && c != "" && c != ip.Country {
				c = ui.Yellow(c)
			}
			a := ""
			if x.ASN > 0 {
				a = fmt.Sprintf("AS%d", x.ASN)
			}
			g.Rows = append(g.Rows, []string{x.Source, c, x.City, a, geoType(x)})
		}
		body = append(body, grid(g, iw)...)
	}
	if len(ip.Services) > 0 {
		ok := countOK(ip.Services)
		body = append(body, "", section(fmt.Sprintf("services · %d/%d ok", ok, len(ip.Services))))
		var chips []string
		var detail []string
		for _, s := range ip.Services {
			ic := ui.Icon(2)
			switch s.Status {
			case "ok":
			case "error":
				ic = ui.Dim("·")
			default:
				ic = ui.Icon(0)
				detail = append(detail, ui.Red("✗ ")+ui.Text(s.Name)+ui.Dim(" "+s.Status+" "+s.Detail))
			}
			chip := ic + " " + ui.Text(s.Name)
			if s.Region != "" {
				if ip.Country != "" && len(s.Region) == 2 && !strings.EqualFold(s.Region, ip.Country) {
					chip += " " + ui.Yellow("("+s.Region+")")
				} else {
					chip += " " + ui.Dim("("+s.Region+")")
				}
			}
			chips = append(chips, chip)
		}
		body = append(body, flow(chips, iw)...)
		body = append(body, detail...)
	}
	if b := ip.DNSBL; b != nil {
		body = append(body, "", section("DNS blacklists"))
		if len(b.Listed) == 0 {
			body = append(body, ui.Icon(2)+" "+ui.Text(fmt.Sprintf("clean in all %d lists checked", b.Checked)))
		}
		for _, h := range b.Listed {
			lv := 1
			if h.Major {
				lv = 0
			}
			body = append(body, ui.Icon(lv)+" "+ui.Value(h.Zone)+ui.Dim(" → "+h.Answer))
		}
		if len(b.Listed) > 0 {
			body = append(body, ui.Dim(fmt.Sprintf("%d lists checked", b.Checked)))
		}
		if len(b.Refused) > 0 {
			body = append(body, wrapDim("refused by resolver (not counted): "+strings.Join(b.Refused, ", "), iw)...)
		}
	}
	if d := ip.DTIH; d != nil {
		body = append(body, "", section("Kinetio DTIH · dtih.kinetio.cc"))
		if d.Error != "" {
			body = append(body, ui.Truncate(ui.Dim("· unavailable ("+d.Error+")"), iw))
		} else {
			if d.Listed {
				det := d.MatchNetwork
				if len(d.AttackTypes) > 0 {
					det += " · " + strings.Join(d.AttackTypes, ", ")
				}
				body = append(body, ui.Truncate(ui.Icon(0)+" "+ui.Red("IP listed")+" "+ui.Dim("("+det+")"), iw))
			} else {
				body = append(body, ui.Truncate(ui.Icon(2)+" "+ui.Text(fmt.Sprintf("IP clean (%d entries checked)", d.TotalEntries)), iw))
			}
			if d.Subnet24 != "" {
				if d.Subnet24Hits > 0 {
					lv := 1
					if d.Subnet24Hits >= 3 {
						lv = 0
					}
					body = append(body, ui.Truncate(ui.Icon(lv)+" "+ui.Key(d.Subnet24)+" "+ui.Value(fmt.Sprintf("%d hits", d.Subnet24Hits))+" "+ui.Dim("("+dtihTypesStr(d.Subnet24Types)+")"), iw))
				} else {
					body = append(body, ui.Truncate(ui.Icon(2)+" "+ui.Key(d.Subnet24)+" "+ui.Dim("clean (0 hits)"), iw))
				}
			}
			if d.ASN > 0 && d.ASNPrefixes > 0 {
				if d.ASNHits > 0 {
					body = append(body, ui.Truncate(ui.Icon(1)+" "+ui.Key(fmt.Sprintf("AS%d", d.ASN))+" "+ui.Value(fmt.Sprintf("%d hits", d.ASNHits))+" "+ui.Dim(fmt.Sprintf("across %d prefixes (%s)", d.ASNPrefixes, dtihTypesStr(d.ASNTypes))), iw))
				} else {
					body = append(body, ui.Truncate(ui.Icon(2)+" "+ui.Key(fmt.Sprintf("AS%d", d.ASN))+" "+ui.Dim(fmt.Sprintf("clean across %d prefixes", d.ASNPrefixes)), iw))
				}
			}
		}
	}
	sub := "reputation"
	if ip.Country != "" {
		sub += " · " + ip.Country
	}
	return ui.Box(title("◎", "IP", sub), r.badge("IP"), body, w)
}

// flow lays chips out in columns of equal width.
func flow(chips []string, iw int) []string {
	cw := 0
	for _, c := range chips {
		cw = max(cw, ui.VisibleLen(c))
	}
	cw += 2
	per := max(1, iw/cw)
	var out []string
	for i := 0; i < len(chips); i += per {
		var b strings.Builder
		for j := i; j < i+per && j < len(chips); j++ {
			if j < i+per-1 && j < len(chips)-1 {
				b.WriteString(ui.Pad(chips[j], cw))
			} else {
				b.WriteString(chips[j])
			}
		}
		out = append(out, b.String())
	}
	return out
}

func (r *Report) dpiBox(w int) string {
	if r.IP == nil || r.IP.DPI == nil {
		return ""
	}
	d := r.IP.DPI
	iw := w - 4
	f := 1.0
	if d.Total > 0 {
		f = 1 - float64(d.Blocked)/float64(d.Total)
	}
	body := metrics([]metric{{"Reachability", f, fmt.Sprintf("%d/%d", d.Total-d.Blocked, d.Total), ui.LevelOf(f), "verdict: " + d.Verdict}}, iw)
	body = append(body, "")
	hdr := []string{"", "probe", "kind", "status", "detail"}
	var rows [][]string
	for _, p := range d.Probes {
		ic := ui.Icon(2)
		st := ui.Green(p.Status)
		switch p.Status {
		case "ok":
		case "error":
			ic, st = ui.Dim("·"), ui.Dim(p.Status)
		default:
			ic, st = ui.Icon(0), ui.Red(p.Status)
		}
		rows = append(rows, []string{ic, ui.Text(p.Name), ui.Key(p.Kind), st, ui.Dim(p.Detail)})
	}
	body = append(body, rawGrid(hdr, rows, nil, iw)...)
	badge := ui.Pill("clean", ui.CGood)
	if d.Blocked > 0 {
		badge = ui.Pill(d.Verdict, ui.CBad)
	}
	return ui.Box(title("⊘", "DPI / routing", d.Reason), badge, body, w)
}

func (r *Report) longBox(w int) string {
	l := r.Long
	if l == nil {
		return ""
	}
	iw := w - 4
	fc := 1 - linFrac(l.CPUCV, 0, 15)
	fs := 1 - linFrac(l.StealMax, 0, 10)
	cpu := make([]float64, len(l.CPU))
	for i, s := range l.CPU {
		cpu[i] = s.Rate
	}
	body := metrics([]metric{
		{"CPU stability", fc, fmt.Sprintf("cv %.1f%%", l.CPUCV), ui.LevelOf(fc), ui.SparkGradient(cpu, 24)},
		{"Steal max", fs, fmt.Sprintf("%.2f%%", l.StealMax), ui.LevelOf(fs), fmt.Sprintf("avg %.2f%% · %d samples", l.StealAvg, len(l.CPU))},
	}, iw)
	body = append(body, "", section("smokeping"))
	hdr := []string{"target", "p50", "p95", "p99", "loss", "spikes", ""}
	var rows [][]string
	for _, x := range l.Targets {
		var rtt []float64
		for _, p := range l.Pings[x.ID] {
			if p.RTT >= 0 {
				rtt = append(rtt, p.RTT)
			}
		}
		loss := ui.Dim(fmt.Sprintf("%.2f%%", x.LossPct))
		if x.LossPct >= 1 {
			loss = ui.Red(fmt.Sprintf("%.2f%%", x.LossPct))
		} else if x.LossPct > 0 {
			loss = ui.Yellow(fmt.Sprintf("%.2f%%", x.LossPct))
		}
		rows = append(rows, []string{ui.Key(x.ID + " " + x.City), ui.Value(ms(x.P50)), ui.Text(ms(x.P95)), ui.Text(ms(x.P99)), loss, ui.Text(fmt.Sprint(x.Spikes)), ui.Spark(rtt, 16, true)})
	}
	body = append(body, rawGrid(hdr, rows, map[int]bool{1: true, 2: true, 3: true, 4: true, 5: true}, iw)...)
	if len(l.Intervals) > 0 {
		iv := Table{Headers: []string{"interval", "cpu avg", "cpu min", "steal max"}, Right: map[int]bool{1: true, 2: true, 3: true}}
		for _, x := range l.Targets {
			iv.Headers = append(iv.Headers, x.ID)
			iv.Right[len(iv.Headers)-1] = true
		}
		for _, x := range l.Intervals {
			row := []string{fmt.Sprintf("%s–%s", dur(x.From), dur(x.To)), f0(x.CPUAvg), f0(x.CPUMin), pct(x.StealMax)}
			for _, it := range x.Targets {
				row = append(row, fmt.Sprintf("%.0f/%.0f/%.1f%%", it.P50, it.P95, it.LossPct))
			}
			iv.Rows = append(iv.Rows, row)
		}
		iv.Note = "per target: p50/p95 ms / loss"
		body = append(body, "", section("intervals"))
		body = append(body, grid(iv, iw)...)
	}
	if len(l.Events) > 0 {
		body = append(body, "", section(fmt.Sprintf("events · %d", len(l.Events))))
		for i, e := range l.Events {
			if i >= 8 {
				body = append(body, ui.Dim(fmt.Sprintf("… %d more in JSON", len(l.Events)-8)))
				break
			}
			body = append(body, ui.Truncate(ui.Icon(1)+" "+ui.Key(dur(e.T))+" "+ui.Text(e.Kind)+" "+ui.Dim(strings.TrimSpace(e.Target+" "+e.Detail)), iw))
		}
	}
	return ui.Box(title("◷", "Long run", dur(l.Seconds)), r.badge("Long"), body, w)
}

// Final is the closing card: big grade letter, area grades with the reasons behind
// them, pros/cons. The version line, links and errors go under the card, so the
// card itself can be screenshotted clean. verbose expands the full grade breakdown.
func (r *Report) Final(w int, links []string, verbose bool) string {
	s := r.Overall
	if s == nil {
		r.summarize()
		s = r.Overall
	}
	iw := w - 4
	big := ui.BigGrade(s.Grade)
	bigW := 0
	for _, l := range big {
		bigW = max(bigW, ui.VisibleLen(l))
	}
	var right []string
	head := s.Verdict
	if ui.Color {
		head = ui.Style().Bold(true).Foreground(ui.GradeHex(s.Grade)).Render(s.Verdict)
	}
	right = append(right, head)
	var chips []string
	for _, b := range r.Verdict {
		chips = append(chips, ui.Key(b.Area)+" "+ui.GradeColor(b.Grade))
	}
	right = append(right, strings.Join(chips, ui.Dim("  ·  ")))
	right = append(right, "")
	for _, p := range s.Pros {
		right = append(right, ui.Green("✓ ")+ui.Text(p))
	}
	for _, c := range s.Cons {
		right = append(right, ui.Red("✗ ")+ui.Text(c))
	}
	if len(s.Pros)+len(s.Cons) == 0 {
		right = append(right, ui.Dim("no notable findings"))
	}
	var body []string
	gap := 3
	rw := iw - 2 - bigW - gap
	if rw >= 40 {
		n := max(len(big), len(right))
		top := 0
		for i := 0; i < n; i++ {
			a := strings.Repeat(" ", bigW)
			if j := i - top; j >= 0 && j < len(big) {
				a = ui.Pad(big[j], bigW)
			}
			b := ""
			if i < len(right) {
				b = ui.Truncate(right[i], rw)
			}
			body = append(body, strings.TrimRight("  "+a+strings.Repeat(" ", gap)+b, " "))
		}
	} else {
		for _, l := range big {
			body = append(body, "  "+l)
		}
		body = append(body, "")
		for _, l := range right {
			body = append(body, ui.Truncate(l, iw))
		}
	}
	body = append(body, "")
	for _, b := range r.Verdict {
		l := ui.Key(ui.Pad(b.Area, 5)) + " " + ui.Pad(ui.GradeColor(b.Grade), 2) + "  " + ui.Text(b.Summary)
		body = append(body, ui.Truncate(l, iw))
		for _, x := range areaReasons(b, verbose) {
			body = append(body, reasonLines("↳ "+x, 10, iw, verbose)...)
		}
		if verbose && AreaRules[b.Area] != "" {
			body = append(body, reasonLines(AreaRules[b.Area], 12, iw, true)...)
		}
	}
	if verbose {
		body = append(body, "", ui.Key("Overall")+" "+ui.GradeColor(s.Grade)+"  "+ui.Text(s.Formula))
		for _, x := range s.Reasons {
			body = append(body, reasonLines("↳ "+x, 10, iw, true)...)
		}
		body = append(body, reasonLines(OverallRule, 12, iw, true)...)
	} else if len(s.Reasons) > 0 {
		body = append(body, "", ui.Truncate(ui.Key("Overall")+" "+ui.GradeColor(s.Grade)+"  "+ui.Dim("↳ "+s.Reasons[0]), iw))
	}
	tt := ui.Bold("Verdict")
	if ui.Color {
		tt = ui.Brand("Verdict")
	}
	out := "\n" + ui.Box(ui.Accent("★")+" "+tt, ui.Pill("overall "+s.Grade, ui.GradeHex(s.Grade)), body, w)
	// footer under the card
	foot := []string{ui.Dim(fmt.Sprintf("%s %s · %s · %s", app.Name+"-cli", r.Version, r.Profile, dur(r.Seconds)))}
	for _, l := range links {
		foot = append(foot, ui.Key("→ ")+ui.Cyan(l))
	}
	if len(r.Errors) > 0 {
		foot = append(foot, ui.Icon(1)+" "+ui.Yellow(strings.Join(r.Errors, "; ")))
	}
	if !strings.HasSuffix(out, "\n") {
		out += "\n"
	}
	for _, l := range foot {
		out += ui.Truncate("  "+l, w) + "\n"
	}
	return out
}

// reasonLines renders a dim reason indented by ind: truncated to one line, or
// word-wrapped (continuations aligned after "↳ ") when wrap is set.
func reasonLines(text string, ind, w int, wrap bool) []string {
	pad := strings.Repeat(" ", ind)
	if !wrap {
		return []string{ui.Truncate(pad+ui.Dim(text), w)}
	}
	cont := pad
	if strings.HasPrefix(text, "↳ ") {
		cont += "  "
	}
	var lines []string
	cur, prefix := "", pad
	for _, word := range strings.Fields(text) {
		if cur != "" && ui.VisibleLen(prefix+cur+" "+word) > w {
			lines = append(lines, prefix+ui.Dim(cur))
			cur, prefix = "", cont
		}
		if cur != "" {
			cur += " "
		}
		cur += word
	}
	lines = append(lines, prefix+ui.Dim(cur))
	for i := range lines {
		lines[i] = ui.Truncate(lines[i], w)
	}
	return lines
}
