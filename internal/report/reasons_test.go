package report

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/PalMeany/tested-cli/internal/cpubench"
	"github.com/PalMeany/tested-cli/internal/disk"
	"github.com/PalMeany/tested-cli/internal/ipcheck"
	"github.com/PalMeany/tested-cli/internal/long"
	"github.com/PalMeany/tested-cli/internal/membench"
	"github.com/PalMeany/tested-cli/internal/netbench"
	"github.com/PalMeany/tested-cli/internal/ui"
	"github.com/muesli/termenv"
)

func hasReason(b Badge, sub string) bool {
	for _, r := range b.Reasons {
		if strings.Contains(r, sub) {
			return true
		}
	}
	return false
}

func TestAreaReasons(t *testing.T) {
	c := GradeCPU(&cpubench.Result{Threads: 4, Scaling: 78, StealAvg: 0.2, StealMax: 1.0})
	if c.Grade != "B" || !hasReason(c, "multi-core scaling 78%") || !hasReason(c, "≥85%") || hasReason(c, "steal") {
		t.Fatalf("cpu %+v", c)
	}
	c = GradeCPU(&cpubench.Result{Threads: 1, StealAvg: 0.3, StealMax: 1.0})
	if c.Grade != "A" || len(c.Reasons) != 0 {
		t.Fatalf("cpu low avg small peak %+v", c)
	}
	c = GradeCPU(&cpubench.Result{Threads: 1, StealAvg: 0.2, StealMax: 6.5})
	if c.Grade != "B" || !hasReason(c, "steal peak 6.5% (<5% for A)") {
		t.Fatalf("cpu high peak %+v", c)
	}
	c = GradeCPU(&cpubench.Result{Threads: 1, StealAvg: 1.4, StealMax: 2.0, Sustained: &cpubench.Sustained{Seconds: 60, DropPct: 7}})
	if c.Grade != "B" || !hasReason(c, "steal avg 1.4% (<1% for A)") || !hasReason(c, "sustained drop 7%") {
		t.Fatalf("cpu %+v", c)
	}
	d := GradeDisk(&disk.Result{Direct: true, RandRead: &disk.Phase{IOPS: 18200}, RandWrite: &disk.Phase{IOPS: 9000}, SeqWrite: &disk.Phase{MBps: 80}})
	if d.Grade != "F" || !hasReason(d, "→ F") {
		t.Fatalf("disk grade %+v", d)
	}
	for _, want := range []string{"4K rand read 18.2k IOPS (<50k for A)", "4K rand write 9.0k IOPS (<30k for A)", "seq write 80 MB/s"} {
		if !hasReason(d, want) {
			t.Fatalf("disk: no %q in %v", want, d.Reasons)
		}
	}
	n := GradeNet(&netbench.Result{BestDL: 420, BloatGrade: "C", BloatMs: 120,
		Pings: []netbench.Ping{{City: "Paris", Recv: 9, LossPct: 10}}})
	for _, want := range []string{"download 420 Mbps (<900 Mbps for A)", "bufferbloat +120 ms", "worst 10.0% (Paris)"} {
		if !hasReason(n, want) {
			t.Fatalf("net: no %q in %v", want, n.Reasons)
		}
	}
	l := GradeLong(&long.Result{StealMax: 2.5, CPUCV: 6, Targets: []long.TargetSummary{{City: "Riga", LossPct: 1.5}}})
	if l.Grade != "C" || !hasReason(l, "steal max 2.5%") || !hasReason(l, "cpu cv 6.0%") || !hasReason(l, "1.50% to Riga") {
		t.Fatalf("long %+v", l)
	}
	if a := GradeCPU(&cpubench.Result{Threads: 4, Scaling: 95}); a.Grade != "A" || len(a.Reasons) != 0 {
		t.Fatalf("clean cpu %+v", a)
	}
}

// Old reports stored notes without points; GradeIP recomputes the deductions.
func TestGradeIPPenalties(t *testing.T) {
	ip := &ipcheck.Result{Country: "PL", Hosting: true, Score: 57, Notes: []string{"geo databases disagree"},
		Mismatch: true, Countries: map[string]int{"PL": 7, "IQ": 1}, Geo: []ipcheck.Geo{{Country: "PL"}},
		Services: []ipcheck.Service{{Name: "JetBrains", Status: "ok", Region: "IQ"}},
		DNSBL:    &ipcheck.DNSBL{Checked: 23, Listed: []ipcheck.DNSBLHit{{Zone: "b.barracudacentral.org", Major: true}}}}
	b := GradeIP(ip)
	if b.Grade != "D" || !strings.HasPrefix(b.Reasons[0], "−25 listed in 1 DNSBL") || !hasReason(b, "−5 hosting") ||
		!hasReason(b, "−10 geo databases disagree (PL×7 IQ×1)") || !hasReason(b, "JetBrains → IQ") || !hasReason(b, "score 57/100") {
		t.Fatalf("ip %+v", b)
	}
}

func TestExplainCap(t *testing.T) {
	bs := []Badge{{Area: "CPU", Grade: "A"}, {Area: "Disk", Grade: "A"}, {Area: "Net", Grade: "A"}, {Area: "IP", Grade: "F", Reasons: []string{"−30 Tor exit"}}}
	e := Explain(bs)
	if e.Grade != "C" || !strings.Contains(e.Formula, "mean(CPU A, Disk A, Net A, IP F) = 4.00 → B → capped at C (worst+2)") {
		t.Fatalf("%+v", e)
	}
	if len(e.Reasons) < 2 || !strings.HasPrefix(e.Reasons[0], "capped at C by IP (F)") || !strings.Contains(e.Reasons[1], "IP F: −30 Tor exit") {
		t.Fatalf("%+v", e.Reasons)
	}
	if e := Explain([]Badge{{Area: "CPU", Grade: "A"}, {Area: "Disk", Grade: "A"}}); e.Grade != "A" || len(e.Reasons) != 0 {
		t.Fatalf("%+v", e)
	}
}

func TestFinalFooterAndVerbose(t *testing.T) {
	defer ui.Setup(ui.Resolved{})
	ui.Setup(ui.Resolved{Fancy: true, Profile: termenv.Ascii})
	r := fixture()
	out := r.Final(96, []string{"save it: --json result.json"}, false)
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	bottom := -1
	for i, l := range lines {
		if strings.HasPrefix(l, "╰") {
			bottom = i
		}
	}
	if bottom < 0 || bottom+2 >= len(lines)+1 || !strings.HasPrefix(lines[bottom+1], "  tested-cli v0.2.0 · long") ||
		!strings.Contains(lines[bottom+2], "→ save it") {
		t.Fatalf("footer not under the card:\n%s", out)
	}
	box := strings.Join(lines[:bottom+1], "\n")
	if strings.Contains(box, "tested-cli v0.2.0") || !strings.Contains(box, "↳ steal avg 4.2%") || !strings.Contains(box, "Overall") {
		t.Fatalf("card:\n%s", box)
	}
	if strings.Contains(box, "mean(") || strings.Contains(box, "A: steal avg <1%") {
		t.Fatalf("breakdown without -v:\n%s", box)
	}
	v := r.Final(96, nil, true)
	for _, want := range []string{"mean(CPU", "A: steal avg <1%", "at most worst+2"} {
		if !strings.Contains(v, want) {
			t.Fatalf("verbose: no %q\n%s", want, v)
		}
	}
	for _, l := range strings.Split(v, "\n") {
		if ui.VisibleLen(l) > 96 {
			t.Fatalf("too wide %d: %q", ui.VisibleLen(l), l)
		}
	}
}

func TestSummaryReasonsJSON(t *testing.T) {
	r := fixture()
	b, _ := json.Marshal(r.Overall)
	if r.Overall.Grade == "A" || !strings.Contains(string(b), `"reasons":[`) || !strings.Contains(string(b), `"formula":"mean(`) {
		t.Fatalf("%s", b)
	}
}

func TestGradeMem(t *testing.T) {
	m := &membench.Result{Threads: 2, LatencyNS: 105, Read: &membench.BW{Kernel: "read", Single: 18, Multi: 31, Scaling: 1.7}}
	if b := GradeMem(m); b.Grade != "A" || len(b.Reasons) != 0 {
		t.Fatalf("fast RAM: %+v", b)
	}
	m = &membench.Result{Threads: 8, LatencyNS: 260, Read: &membench.BW{Kernel: "read", Single: 5, Multi: 5.5, Scaling: 1.1}}
	b := GradeMem(m)
	if b.Grade != "C" || len(b.Reasons) != 3 {
		t.Fatalf("slow RAM: %+v", b)
	}
	m = &membench.Result{Threads: 2, LatencyNS: 105, Read: &membench.BW{Kernel: "read", Single: 18, Multi: 31, Scaling: 1.7},
		Oversell: &membench.Oversell{Level: "strong", Signals: []membench.Signal{{Weight: 4, Text: "balloon is inflated"}}}}
	if b := GradeMem(m); b.Grade != "C" || !strings.Contains(b.Reasons[0], "balloon is inflated") || !strings.Contains(b.Summary, "oversell") {
		t.Fatalf("oversold RAM: %+v", b)
	}
	if b := GradeMem(&membench.Result{Error: "boom"}); b.Grade != "?" {
		t.Fatalf("error: %+v", b)
	}
}

// Loss to one far target is the route's problem; loss everywhere is the server's.
func TestLongHaulLoss(t *testing.T) {
	mk := func(fra, msk, nyc, sin float64) *long.Result {
		return &long.Result{StealMax: 1, CPUCV: 4, Targets: []long.TargetSummary{
			{City: "Falkenstein", P50: 5.6, LossPct: fra}, {City: "Moscow", P50: 40, LossPct: msk},
			{City: "New York", P50: 81, LossPct: nyc}, {City: "Singapore", P50: 148, LossPct: sin}}}
	}
	if b := GradeLong(mk(0, 0, 0, 25.13)); b.Grade != "A" || !hasReason(b, "25.1% to Singapore") {
		t.Fatalf("isolated far loss: %+v", b)
	}
	if b := GradeLong(mk(6, 0, 0, 0)); b.Grade != "D" {
		t.Fatalf("near loss: %+v", b)
	}
	if b := GradeLong(mk(0, 0, 3, 25)); b.Grade != "D" {
		t.Fatalf("half of the targets lossy: %+v", b)
	}
	n := &netbench.Result{BestDL: 7080, BloatGrade: "A+", Pings: []netbench.Ping{
		{City: "Falkenstein", Recv: 10, P50: 5}, {City: "Moscow", Recv: 10, P50: 40},
		{City: "Warsaw", Recv: 10, P50: 21}, {City: "Singapore", Recv: 8, P50: 237, LossPct: 33.3}}}
	if b := GradeNet(n); b.Grade != "A" || !hasReason(b, "not graded") {
		t.Fatalf("net far loss: %+v", b)
	}
	n.Pings[1].LossPct = 10
	n.Pings = append(n.Pings, netbench.Ping{City: "Paris", Recv: 10, P50: 10})
	if b := GradeNet(n); b.Grade != "B" || !hasReason(b, "worst 10.0% (Moscow)") {
		t.Fatalf("net near loss: %+v", b)
	}
}
