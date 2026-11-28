package report

import (
	"fmt"
	"io"
	"math"
	"sort"
	"strings"

	"github.com/PalMeany/tested-cli/internal/ui"
)

// Summary is the overall grade with the main pros and cons.
type Summary struct {
	Grade   string   `json:"grade"`
	Verdict string   `json:"verdict"`
	Pros    []string `json:"pros,omitempty"`
	Cons    []string `json:"cons,omitempty"`
}

var byOrder = map[int]string{6: "A+", 5: "A", 4: "B", 3: "C", 2: "D", 1: "F"}

// Overall combines area grades: the rounded mean, but never more than two steps
// above the worst area (one F caps the machine at C).
func Overall(bs []Badge) string {
	sum, n, worst := 0, 0, 7
	for _, b := range bs {
		v, ok := order[b.Grade]
		if !ok {
			continue
		}
		sum += v
		n++
		if v < worst {
			worst = v
		}
	}
	if n == 0 {
		return "?"
	}
	g := int(math.Round(float64(sum) / float64(n)))
	if g > worst+2 {
		g = worst + 2
	}
	if g == 6 && worst < 6 {
		g = 5
	}
	return byOrder[g]
}

// VerdictText is the one-phrase meaning of an overall grade.
func VerdictText(g string) string {
	switch g {
	case "A+", "A":
		return "Excellent — honest resources, nothing serious to complain about"
	case "B":
		return "Good — solid server with minor caveats"
	case "C":
		return "Mediocre — usable, but read the cons first"
	case "D":
		return "Poor — noticeable problems"
	case "F":
		return "Bad — serious problems found"
	}
	return "Not enough data for a verdict"
}

type point struct {
	w    float64
	text string
}

// Highlights derives up to n pros and cons from the measured data.
func (r *Report) Highlights(n int) (pros, cons []string) {
	var p, c []point
	pro := func(w float64, f string, a ...any) { p = append(p, point{w, fmt.Sprintf(f, a...)}) }
	con := func(w float64, f string, a ...any) { c = append(c, point{w, fmt.Sprintf(f, a...)}) }

	if x := r.CPU; x != nil {
		switch {
		case x.StealMax < 1:
			pro(9, "No CPU steal (max %.1f%%) — no signs of oversell", x.StealMax)
		case x.StealMax >= 3:
			con(10+x.StealMax, "CPU steal up to %.1f%% — the host is oversold", x.StealMax)
		}
		if x.Threads > 1 && x.Scaling > 0 {
			switch {
			case x.Scaling >= 90:
				pro(6, "Multi-core scales %.0f%% across %d threads", x.Scaling, x.Threads)
			case x.Scaling < 70:
				con(8, "Weak multi-core scaling: %.0f%% of %d threads", x.Scaling, x.Threads)
			}
		}
		if s := x.Sustained; s != nil {
			switch {
			case s.DropPct < 3:
				pro(5, "Stable under %.0f s of full load (−%.1f%%)", s.Seconds, s.DropPct)
			case s.DropPct >= 12:
				con(9, "Throttles under sustained load (−%.0f%%)", s.DropPct)
			}
		}
		switch {
		case x.ScoreSingle >= 1500:
			pro(7, "Fast cores: %.0f pts single-thread (%.1f× EPYC Milan)", x.ScoreSingle, x.ScoreSingle/1000)
		case x.ScoreSingle > 0 && x.ScoreSingle < 600:
			con(6, "Slow cores: %.0f pts single-thread", x.ScoreSingle)
		}
	}
	if d := r.Disk; d != nil {
		b := GradeDisk(d)
		if d.RandRead != nil && d.RandWrite != nil {
			switch b.Grade {
			case "A":
				pro(7, "Fast disk: %s / %s IOPS 4K random read/write", kfmt(d.RandRead.IOPS), kfmt(d.RandWrite.IOPS))
			case "D", "F":
				con(9, "Slow disk: %s / %s IOPS 4K random read/write", kfmt(d.RandRead.IOPS), kfmt(d.RandWrite.IOPS))
			}
		}
		if seq := seqMB(d); seq >= 1000 {
			pro(3, "Sequential I/O at %s", mbfmt(seq))
		}
		if d.SustMBps > 0 && d.BurstMBps > 0 && d.SustMBps < d.BurstMBps*0.5 {
			con(8, "Write cache cliff: %.0f → %.0f MB/s once the cache fills", d.BurstMBps, d.SustMBps)
		}
		if d.Error != "" {
			con(4, "Disk test failed: %s", d.Error)
		}
	}
	if x := r.Net; x != nil {
		switch {
		case x.BestDL >= 900:
			pro(7, "%s down / %s up", mbps(x.BestDL), mbps(x.BestUL))
		case x.BestDL == 0:
			con(10, "No download test succeeded")
		case x.BestDL < 100:
			con(8, "Slow network: %s down", mbps(x.BestDL))
		}
		switch x.BloatGrade {
		case "A+", "A":
			pro(5, "No bufferbloat (+%.0f ms under load)", x.BloatMs)
		case "C", "D", "F":
			con(7, "Bufferbloat: +%.0f ms latency under load", x.BloatMs)
		}
		lossy, total := 0, 0
		for _, pg := range x.Pings {
			if pg.Recv > 0 {
				total++
				if pg.LossPct >= 2 {
					lossy++
				}
			}
		}
		if lossy > 0 {
			con(6, "Packet loss to %d of %d mirrors", lossy, total)
		}
	}
	if ip := r.IP; ip != nil {
		if b := ip.DNSBL; b != nil {
			if len(b.Listed) == 0 {
				pro(6, "IP is clean in %d DNS blacklists", b.Checked)
			} else {
				w, major := 8.0, 0
				var zs []string
				for _, h := range b.Listed {
					zs = append(zs, h.Zone)
					if h.Major {
						major++
					}
				}
				if major > 0 {
					w = 11
				}
				con(w, "IP listed in %d DNSBL: %s", len(b.Listed), strings.Join(zs, ", "))
			}
		}
		var blocked, ok []string
		for _, s := range ip.Services {
			switch s.Status {
			case "ok":
				ok = append(ok, s.Name)
			case "error":
			default:
				blocked = append(blocked, s.Name+" ("+s.Status+")")
			}
		}
		if len(blocked) > 0 {
			con(9+float64(len(blocked)), "%d service(s) restrict this IP: %s", len(blocked), strings.Join(blocked, ", "))
		} else if len(ok) > 0 {
			pro(6, "All %d popular services work from this IP", len(ok))
		}
		if len(ip.Flags) > 0 {
			con(9, "IP flagged as %s", strings.Join(ip.Flags, ", "))
		}
		if ip.Mismatch {
			con(5, "Geo databases disagree on the country (%s)", countriesStr(ip.Countries))
		} else if ip.Country != "" && len(ip.Geo) > 1 {
			pro(3, "All geo databases agree: %s", ip.Country)
		}
		var other []string
		for _, s := range ip.Services {
			if s.Region != "" && ip.Country != "" && len(s.Region) == 2 && !strings.EqualFold(s.Region, ip.Country) {
				other = append(other, s.Name+" → "+s.Region)
			}
		}
		if len(other) > 0 {
			con(3, "Region seen differently by %s", strings.Join(other, ", "))
		}
		if d := ip.DPI; d != nil {
			if d.Verdict == "none" || d.Blocked == 0 {
				pro(4, "No DPI interference (%d probes)", d.Total)
			} else {
				con(10, "DPI interference: %s (%d/%d probes)", d.Verdict, d.Blocked, d.Total)
			}
		}
	}
	if l := r.Long; l != nil {
		loss := 0.0
		for _, t := range l.Targets {
			loss = math.Max(loss, t.LossPct)
		}
		switch {
		case l.StealMax < 2 && l.CPUCV < 5 && loss < 1:
			pro(8, "Stable for %s: CPU cv %.1f%%, loss %.2f%%", dur(l.Seconds), l.CPUCV, loss)
		case loss >= 1:
			con(8, "Packet loss up to %.1f%% during the long run", loss)
		}
		if l.StealMax >= 5 {
			con(9, "CPU steal spikes to %.1f%% over time", l.StealMax)
		}
	}
	return top(p, n), top(c, n)
}

func top(ps []point, n int) []string {
	sort.SliceStable(ps, func(i, j int) bool { return ps[i].w > ps[j].w })
	var out []string
	for i := 0; i < len(ps) && i < n; i++ {
		out = append(out, ps[i].text)
	}
	return out
}

func (r *Report) summarize() {
	g := Overall(r.Verdict)
	pros, cons := r.Highlights(3)
	r.Overall = &Summary{Grade: g, Verdict: VerdictText(g), Pros: pros, Cons: cons}
}

// WritePlainSummary prints the overall grade with pros/cons (plain mode).
func (r *Report) WritePlainSummary(w io.Writer) {
	s := r.Overall
	if s == nil {
		return
	}
	fmt.Fprintf(w, "\n%s %s · %s\n", ui.Bold("Overall"), ui.GradeColor(s.Grade), s.Verdict)
	for _, p := range s.Pros {
		fmt.Fprintf(w, "  + %s\n", p)
	}
	for _, c := range s.Cons {
		fmt.Fprintf(w, "  - %s\n", c)
	}
}
