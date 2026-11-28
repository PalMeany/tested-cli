// Package report defines the versioned JSON schema, verdict grading and text/markdown rendering.
package report

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/PalMeany/tested-cli/internal/cpubench"
	"github.com/PalMeany/tested-cli/internal/disk"
	"github.com/PalMeany/tested-cli/internal/ipcheck"
	"github.com/PalMeany/tested-cli/internal/long"
	"github.com/PalMeany/tested-cli/internal/netbench"
	"github.com/PalMeany/tested-cli/internal/sysinfo"
)

// Badge is one area grade.
type Badge struct {
	Area    string   `json:"area"`
	Grade   string   `json:"grade"` // A+ A B C D F
	Summary string   `json:"summary"`
	Reasons []string `json:"reasons,omitempty"`
}

// Report is the full output (schema_version 1).
type Report struct {
	SchemaVersion int                `json:"schema_version"`
	Tool          string             `json:"tool"`
	Version       string             `json:"version"`
	Profile       string             `json:"profile"`
	Only          []string           `json:"only,omitempty"`
	Started       time.Time          `json:"started_at"`
	Finished      time.Time          `json:"finished_at"`
	Seconds       float64            `json:"duration_sec"`
	Timings       map[string]float64 `json:"timings_sec"`
	System        *sysinfo.Info      `json:"system,omitempty"`
	CPU           *cpubench.Result   `json:"cpu,omitempty"`
	Disk          *disk.Result       `json:"disk,omitempty"`
	Net           *netbench.Result   `json:"net,omitempty"`
	IP            *ipcheck.Result    `json:"ip,omitempty"`
	Long          *long.Result       `json:"long,omitempty"`
	Verdict       []Badge            `json:"verdict"`
	Overall       *Summary           `json:"overall,omitempty"`
	Errors        []string           `json:"errors,omitempty"`
}

// WriteJSON writes indented JSON.
func (r *Report) WriteJSON(w io.Writer) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(r)
}

var order = map[string]int{"A+": 6, "A": 5, "B": 4, "C": 3, "D": 2, "F": 1}

// Worst returns the lower of two grades.
func Worst(a, b string) string {
	if a == "" {
		return b
	}
	if b == "" {
		return a
	}
	if order[a] <= order[b] {
		return a
	}
	return b
}

func down(g string) string {
	switch g {
	case "A+":
		return "A"
	case "A":
		return "B"
	case "B":
		return "C"
	case "C":
		return "D"
	}
	return "F"
}

// GradeCPU grades steal, multi-core scaling and sustained drop.
func GradeCPU(c *cpubench.Result) Badge {
	b := Badge{Area: "CPU"}
	steal := c.StealMax
	g := "A"
	switch {
	case steal >= 15:
		g = "F"
	case steal >= 8:
		g = "D"
	case steal >= 3:
		g = "C"
	case steal >= 1:
		g = "B"
	}
	if steal >= 1 {
		b.Reasons = append(b.Reasons, fmt.Sprintf("steal %.1f%%", steal))
	}
	if c.Threads > 1 && c.Scaling > 0 {
		switch {
		case c.Scaling < 50:
			g = Worst(g, "D")
			b.Reasons = append(b.Reasons, fmt.Sprintf("multi-core scaling %.0f%%", c.Scaling))
		case c.Scaling < 70:
			g = Worst(g, "C")
			b.Reasons = append(b.Reasons, fmt.Sprintf("multi-core scaling %.0f%%", c.Scaling))
		case c.Scaling < 85:
			g = Worst(g, "B")
		}
	}
	if s := c.Sustained; s != nil {
		switch {
		case s.DropPct >= 25:
			g = Worst(g, "D")
		case s.DropPct >= 12:
			g = Worst(g, "C")
		case s.DropPct >= 6:
			g = Worst(g, "B")
		}
		if s.DropPct >= 6 {
			b.Reasons = append(b.Reasons, fmt.Sprintf("sustained drop %.0f%%", s.DropPct))
		}
	}
	b.Grade = g
	b.Summary = fmt.Sprintf("%.0f/%.0f pts · steal %.1f%%", c.ScoreSingle, c.ScoreMulti, steal)
	return b
}

func iopsGrade(iops float64, a, b, c, d float64) string {
	switch {
	case iops >= a:
		return "A"
	case iops >= b:
		return "B"
	case iops >= c:
		return "C"
	case iops >= d:
		return "D"
	}
	return "F"
}

// GradeDisk grades 4K QD16 random read/write IOPS and sequential throughput.
func GradeDisk(d *disk.Result) Badge {
	b := Badge{Area: "Disk"}
	if d.Error != "" || d.RandRead == nil || d.RandWrite == nil {
		b.Grade, b.Summary = "?", "not measured"
		if d.Error != "" {
			b.Reasons = []string{d.Error}
		}
		return b
	}
	g := Worst(iopsGrade(d.RandRead.IOPS, 50000, 15000, 4000, 1000), iopsGrade(d.RandWrite.IOPS, 30000, 8000, 2000, 500))
	if d.SeqWrite != nil && d.SeqWrite.MBps < 100 {
		g = Worst(g, down(iopsGrade(d.SeqWrite.MBps, 1000, 400, 150, 50)))
		b.Reasons = append(b.Reasons, fmt.Sprintf("seq write %.0f MB/s", d.SeqWrite.MBps))
	}
	if d.SustMBps > 0 && d.BurstMBps > 0 && d.SustMBps < d.BurstMBps*0.5 {
		g = Worst(g, "C")
		b.Reasons = append(b.Reasons, fmt.Sprintf("write cache cliff %.0f→%.0f MB/s", d.BurstMBps, d.SustMBps))
	}
	if !d.Direct {
		b.Reasons = append(b.Reasons, "no O_DIRECT ("+d.Mode+")")
	}
	b.Grade = g
	b.Summary = fmt.Sprintf("%s/%s IOPS 4K · %s", kfmt(d.RandRead.IOPS), kfmt(d.RandWrite.IOPS), mbfmt(seqMB(d)))
	return b
}

func seqMB(d *disk.Result) float64 {
	if d.SeqRead != nil {
		return d.SeqRead.MBps
	}
	if d.SeqWrite != nil {
		return d.SeqWrite.MBps
	}
	return 0
}

// GradeNet grades best throughput, bufferbloat and loss.
func GradeNet(n *netbench.Result) Badge {
	b := Badge{Area: "Net"}
	g := iopsGrade(n.BestDL, 900, 400, 100, 30)
	if n.BestDL == 0 {
		g = "F"
		b.Reasons = append(b.Reasons, "no download succeeded")
	}
	if n.BloatGrade != "" {
		bg := n.BloatGrade
		if bg == "A+" {
			bg = "A"
		}
		g = Worst(g, bg)
		if order[bg] <= order["B"] {
			b.Reasons = append(b.Reasons, fmt.Sprintf("bufferbloat +%.0f ms", n.BloatMs))
		}
	}
	lossy := 0
	for _, p := range n.Pings {
		if p.Recv > 0 && p.LossPct >= 2 {
			lossy++
		}
	}
	if lossy > 0 {
		g = Worst(g, down(g))
		b.Reasons = append(b.Reasons, fmt.Sprintf("packet loss to %d target(s)", lossy))
	}
	b.Grade = g
	b.Summary = fmt.Sprintf("%s↓ %s↑ · bloat +%.0f ms", mbps(n.BestDL), mbps(n.BestUL), n.BloatMs)
	return b
}

// GradeIP maps the cleanliness score.
func GradeIP(ip *ipcheck.Result) Badge {
	b := Badge{Area: "IP"}
	s := ip.Score
	switch {
	case s >= 90:
		b.Grade = "A"
	case s >= 75:
		b.Grade = "B"
	case s >= 60:
		b.Grade = "C"
	case s >= 40:
		b.Grade = "D"
	default:
		b.Grade = "F"
	}
	b.Reasons = ip.Notes
	parts := []string{fmt.Sprintf("%d/100", s)}
	if ip.Country != "" {
		parts = append(parts, ip.Country)
	}
	if ip.Hosting {
		parts = append(parts, "hosting")
	}
	if ip.DNSBL != nil {
		parts = append(parts, fmt.Sprintf("%d DNSBL", len(ip.DNSBL.Listed)))
	}
	blocked := 0
	for _, sv := range ip.Services {
		if sv.Status != "ok" && sv.Status != "error" {
			blocked++
		}
	}
	parts = append(parts, fmt.Sprintf("%d/%d services ok", countOK(ip.Services), len(ip.Services)))
	_ = blocked
	b.Summary = strings.Join(parts, " · ")
	return b
}

func countOK(ss []ipcheck.Service) int {
	n := 0
	for _, s := range ss {
		if s.Status == "ok" {
			n++
		}
	}
	return n
}

// Grade fills r.Verdict from the available sections.
func (r *Report) Grade() {
	r.Verdict = nil
	if r.CPU != nil {
		r.Verdict = append(r.Verdict, GradeCPU(r.CPU))
	}
	if r.Disk != nil {
		r.Verdict = append(r.Verdict, GradeDisk(r.Disk))
	}
	if r.Net != nil {
		r.Verdict = append(r.Verdict, GradeNet(r.Net))
	}
	if r.IP != nil {
		r.Verdict = append(r.Verdict, GradeIP(r.IP))
	}
	if r.Long != nil {
		b := Badge{Area: "Long"}
		g := "A"
		if r.Long.StealMax >= 5 || r.Long.CPUCV >= 10 {
			g = "C"
		} else if r.Long.StealMax >= 2 || r.Long.CPUCV >= 5 {
			g = "B"
		}
		loss := 0.0
		spikes := 0
		for _, t := range r.Long.Targets {
			if t.LossPct > loss {
				loss = t.LossPct
			}
			spikes += t.Spikes
		}
		if loss >= 1 {
			g = Worst(g, "C")
		}
		if loss >= 5 {
			g = Worst(g, "D")
		}
		b.Grade = g
		b.Summary = fmt.Sprintf("cpu cv %.1f%% · steal max %.1f%% · loss %.2f%% · %d spikes", r.Long.CPUCV, r.Long.StealMax, loss, spikes)
		r.Verdict = append(r.Verdict, b)
	}
	r.summarize()
}

func kfmt(v float64) string {
	if v >= 1000 {
		return fmt.Sprintf("%.1fk", v/1000)
	}
	return fmt.Sprintf("%.0f", v)
}

func mbfmt(v float64) string {
	if v >= 1000 {
		return fmt.Sprintf("%.2f GB/s", v/1000)
	}
	return fmt.Sprintf("%.0f MB/s", v)
}

func mbps(v float64) string {
	if v >= 1000 {
		return fmt.Sprintf("%.2f Gbps", v/1000)
	}
	return fmt.Sprintf("%.0f Mbps", v)
}

func bytesFmt(b uint64) string {
	const g = 1 << 30
	if b >= g {
		return fmt.Sprintf("%.1f GiB", float64(b)/g)
	}
	return fmt.Sprintf("%d MiB", b>>20)
}
