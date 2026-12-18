package report

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/PalMeany/tested-cli/internal/cpubench"
	"github.com/PalMeany/tested-cli/internal/disk"
	"github.com/PalMeany/tested-cli/internal/ipcheck"
	"github.com/PalMeany/tested-cli/internal/long"
	"github.com/PalMeany/tested-cli/internal/membench"
	"github.com/PalMeany/tested-cli/internal/netbench"
	"github.com/PalMeany/tested-cli/internal/sysinfo"
	"github.com/PalMeany/tested-cli/internal/ui"
	"github.com/muesli/termenv"
)

func fixture() *Report {
	r := &Report{SchemaVersion: 1, Tool: "tested", Version: "v0.2.0", Profile: "long", Seconds: 3720, Timings: map[string]float64{}}
	r.System = &sysinfo.Info{Hostname: "vps-1", OS: "Debian GNU/Linux 12 (bookworm)", Kernel: "6.1.0-28-amd64", Arch: "amd64",
		CPUModel: "AMD EPYC 7763 64-Core Processor With A Very Long Marketing Name", Cores: 4, Threads: 4, MaxMHz: 3500,
		RAMBytes: 8 << 30, RAMAvailable: 6 << 30, SwapBytes: 2 << 30, DiskBytes: 80 << 30, DiskFree: 61 << 30, Virt: "KVM", VirtDetail: "QEMU Standard PC",
		TCPCC: "bbr", Qdisc: "fq", IPv4: true, UptimeSec: 86400 * 3, LoadAvg: "0.10 0.05 0.01"}
	r.CPU = &cpubench.Result{Threads: 4, ScoreSingle: 1080, ScoreMulti: 3900, Scaling: 90, StealAvg: 4.2, StealMax: 4.2,
		IdleMHz: 2200, LoadMHz: 4100, LoadStartMHz: 4310, LoadEndMHz: 3905, FreqDropPct: 9.4,
		CoreFreqs: []cpubench.CoreFreq{
			{Core: 0, StartMHz: 4311, EndMHz: 3910},
			{Core: 1, StartMHz: 4315, EndMHz: 3900},
			{Core: 2, StartMHz: 4305, EndMHz: 3905},
			{Core: 3, StartMHz: 4310, EndMHz: 3905},
		},
		Single:    []cpubench.Run{{Workload: "sha256", Unit: "MB/s", Rate: 1100}},
		Multi:     []cpubench.Run{{Workload: "sha256", Unit: "MB/s", Rate: 4000, StealPct: 4.2, CV: 3}},
		Sustained: &cpubench.Sustained{Seconds: 75, DropPct: 14, Samples: []cpubench.Sample{{Rate: 10}, {Rate: 9}, {Rate: 8}}}}
	r.Disk = &disk.Result{Dir: "/root", FS: "ext4", Mode: "O_DIRECT", Direct: true, FileBytes: 1 << 30,
		SeqWrite: &disk.Phase{MBps: 900, IOPS: 900}, SeqRead: &disk.Phase{MBps: 1500, IOPS: 1500},
		RandRead: &disk.Phase{IOPS: 60000, MBps: 240, LatP99: 900}, RandWrite: &disk.Phase{IOPS: 35000, MBps: 140, LatP99: 1200},
		WriteCurve: []float64{1200, 1100, 600, 400, 380}, BurstMBps: 1150, SustMBps: 390}
	r.Net = &netbench.Result{
		Pings: []netbench.Ping{
			{ID: "fra-x", City: "Frankfurt", CC: "DE", Recv: 10, Sent: 10, P50: 3.2, Jitter: 0.3, Samples: []float64{3, 3.1, 3.5, 3.2, 6, 3}},
			{ID: "nyc-y", City: "New York", CC: "US", Recv: 9, Sent: 10, LossPct: 10, P50: 88, Jitter: 2, Samples: []float64{88, 90, 87, 120}},
			{ID: "dead", City: "Nowhere", CC: "--", Sent: 10, LossPct: 100, Error: "dial tcp: i/o timeout"},
		},
		Speeds: []netbench.Speed{{ID: "fra-x", City: "Frankfurt", Dir: "download", Streams: 8, Mbps: 940, PeakMbps: 980, IdleRTT: 3, LoadedRTT: 40, BloatMs: 37},
			{ID: "fra-x", City: "Frankfurt", Dir: "upload", Streams: 8, Mbps: 870}, {ID: "nyc-y", Dir: "download", Error: "HTTP 429"}},
		BestDL: 940, BestUL: 870, BloatMs: 37, BloatGrade: "B",
	}
	r.IP = &ipcheck.Result{IPv4: "203.0.113.7", ASN: 64500, Org: "Example Hosting GmbH", Country: "DE", Hosting: true, Score: 71,
		Mismatch: true, Countries: map[string]int{"DE": 5, "NL": 1}, Notes: []string{"geo databases disagree"},
		Geo:      []ipcheck.Geo{{Source: "ipinfo.io", Country: "DE", City: "Frankfurt", ASN: 64500}, {Source: "maxmind", Country: "NL"}},
		Services: []ipcheck.Service{{Name: "Google", Status: "ok", Region: "DE"}, {Name: "ChatGPT", Status: "blocked", Detail: "unsupported_country"}, {Name: "Netflix", Status: "ok", Region: "NL"}},
		DNSBL:    &ipcheck.DNSBL{Checked: 23, Listed: []ipcheck.DNSBLHit{{Zone: "b.barracudacentral.org", Answer: "127.0.0.2", Major: true}}},
		DTIH:     &ipcheck.DTIH{TotalEntries: 35000, Subnet24: "203.0.113.0/24", Subnet24Hits: 1, Subnet24Types: map[string]int{"scanner": 1}, ASN: 64500, ASNPrefixes: 4, ASNHits: 5, ASNTypes: map[string]int{"scanner": 4, "bruteforce": 1}},
		DPI:      &ipcheck.DPI{Reason: "flag", Verdict: "tcp16-freeze", Blocked: 1, Total: 2, Probes: []ipcheck.DPIProbe{{Name: "hetzner", Kind: "tcp16", Status: "blocked", Detail: "froze at 16 KB"}, {Name: "google", Kind: "sni", Status: "ok"}}}}
	r.Mem = &membench.Result{BufferBytes: 512 << 20, Threads: 4, LatencyNS: 104.3,
		Read: &membench.BW{Kernel: "read", Single: 18.2, Multi: 31.5, Scaling: 1.73, CV: 0.4}, Write: &membench.BW{Kernel: "write", Single: 12.5, Multi: 14.9, Scaling: 1.19},
		Copy: &membench.BW{Kernel: "copy", Single: 31, Multi: 31, Scaling: 1}, Levels: []membench.Lat{{Bytes: 16 << 10, Label: "L1", NS: 1.1}, {Bytes: 256 << 20, Label: "RAM", NS: 104.3}},
		Pinned: true, Ladder: []membench.Step{{Threads: 1, Read: 18.2, Write: 12.5, Copy: 31}, {Threads: 2, Read: 30, Write: 14.9, Copy: 33}, {Threads: 4, Read: 31.5, Write: 14.9, Copy: 31}},
		LatDist: &membench.Dist{P50: 99, P95: 120, P99: 131, Batch: 16},
		Loaded:  []membench.Loaded{{LoadPct: 0, Dist: membench.Dist{P50: 99, P95: 120, P99: 131}}, {LoadPct: 100, LoadGBps: 28, Dist: membench.Dist{P50: 140, P95: 180, P99: 220}}},
		Random:  []membench.Random{{Mode: "read", MLP: 1, NS: 104, GBps: 0.6}, {Mode: "read", MLP: 16, NS: 8, GBps: 8}, {Mode: "mix70", MLP: 4, NS: 26, GBps: 2.5}},
		NUMA:    &membench.NUMA{Nodes: 2, CPUNodes: []int{0, 1}, MemNodes: []int{0, 1}, BW: [][]float64{{30, 18}, {18, 30}}, Lat: [][]float64{{100, 160}, {160, 100}}, Placed: "mbind"},
		Theory:  &membench.Theory{Channels: 2, MTs: 3200, Width: 64, Type: "DDR4", DIMMs: 2, GBps: 51.2, EffPct: 61.5},
		Oversell: &membench.Oversell{Level: "signs", Score: 3, SlowPct: 1.4, Balloon: &membench.Balloon{Driver: "virtio_balloon", Features: []string{"stats", "free_page_reporting"}},
			Touch:    &membench.Touch{Bytes: 5 << 30, Avail: 7 << 30, Limit: "MemAvailable", PctOfAvail: 71, Seconds: 4.2, Blocks: 5120, FirstGBps: 2.1, FirstP50: 400, FirstP99: 900, ReGBps: 19, ReP99: 80, ReSlow: 72, SlowBlocks: 72},
			Share:    &membench.Share{Bytes: 128 << 20, PauseSec: 4.2, SameUS: 30, UniqUS: 28, Ratio: 1.07},
			MemTotal: 7 << 30, Claimed: 8 << 30, ClaimedSrc: "SMBIOS", StealPct: 0.4,
			Signals: []membench.Signal{{Weight: 2, Text: "1.4% of memory already written answered slowly on re-read (max 12.0 ms per MiB)"}, {Weight: 1, Text: "free page reporting on: RAM the guest frees goes back to the host"}, {Weight: 0, Text: "balloon driver virtio_balloon present"}}}}
	r.Long = &long.Result{Seconds: 3600, CPUCV: 3, StealMax: 1.2, CPU: []long.CPUSample{{Rate: 100}, {Rate: 98}, {Rate: 101}},
		Targets:   []long.TargetSummary{{ID: "fra-x", City: "Frankfurt", P50: 3, P95: 4, P99: 9, LossPct: 0.1, Spikes: 2}},
		Intervals: []long.Interval{{From: 0, To: 600, CPUAvg: 100, CPUMin: 97, StealMax: 1, Targets: []long.IntervalTarget{{ID: "fra-x", P50: 3, P95: 4}}}},
		Events:    []long.Event{{T: 1200, Kind: "rtt_spike", Target: "fra-x", Detail: "48 ms"}},
		Pings:     map[string][]long.PingPoint{"fra-x": {{RTT: 3}, {RTT: 4}, {RTT: -1}, {RTT: 9}}}}
	r.Grade()
	return r
}

func fancyAll(r *Report, w int) string {
	host := &ipcheck.Geo{IP: "203.0.113.7", City: "Frankfurt", Country: "DE", ASN: 64500, Org: "Example Hosting GmbH"}
	return Header(r.Version, r.Profile, "1h", w) + r.HostCard(host, w) + r.Pretty(w, "cpu", "mem", "disk", "net", "ip", "dpi", "long") + r.Final(w, []string{"JSON report  r.json"}, false)
}

func TestPrettyWidths(t *testing.T) {
	defer ui.Setup(ui.Resolved{})
	for _, color := range []bool{false, true} {
		ui.Setup(ui.Resolved{Color: color, Fancy: true, Profile: termenv.TrueColor})
		for _, term := range []int{40, 60, 80, 96, 160, 250} {
			w := ui.Width(term)
			out := fancyAll(fixture(), w)
			if w > 96 || (term >= 40 && term <= 96 && w != term) {
				t.Fatalf("width %d for term %d", w, term)
			}
			for i, l := range strings.Split(out, "\n") {
				n := ui.VisibleLen(l)
				if n > w {
					t.Errorf("color=%v term=%d line %d is %d cols: %q", color, term, i, n, ui.Strip(l))
				}
				s := ui.Strip(l)
				if strings.HasPrefix(s, "│") || strings.HasPrefix(s, "╭") || strings.HasPrefix(s, "╰") {
					if n != w {
						t.Errorf("color=%v term=%d box line %d is %d cols, want %d: %q", color, term, i, n, w, s)
					}
				}
			}
			if !color && strings.Contains(out, "\x1b") {
				t.Fatalf("no-color fancy output contains ANSI escapes (term %d)", term)
			}
		}
	}
}

func TestPrettyContent(t *testing.T) {
	defer ui.Setup(ui.Resolved{})
	ui.Setup(ui.Resolved{Color: true, Fancy: true, Profile: termenv.TrueColor})
	out := fancyAll(fixture(), 96)
	if !strings.Contains(out, "\x1b[1;38;2;") {
		t.Fatal("truecolor escapes missing")
	}
	plain := ui.Strip(out)
	for _, want := range []string{
		"tested-cli", "v0.2.0", "╭─ ▸ Host", "EPYC", "8.0 GiB", "Swap", "2.0 GiB", "80.0 GiB", "203.0.113.7", "Frankfurt, DE", "AS64500", "Debian", "KVM",
		"◆ CPU", "frequency (MHz, stress start -> end", "c0:", "4311 -> 3910", "−9.4% drop", "▰", "▱", "✓", "⚠", "✗", "◷ Long run", "⊘ DPI", "tcp16-freeze",
		"Frankfurt", "fra-x", "▁", "HTTP 429", "100%", "Google (DE)", "Netflix (NL)", "ChatGPT", "barracuda", "Kinetio DTIH", "scanner×4", "★ Verdict", "████", "JSON report  r.json",
	} {
		if !strings.Contains(plain, want) {
			t.Errorf("fancy output lacks %q", want)
		}
	}
	// pros/cons in the final card
	o := fixture().Overall
	if o == nil || o.Grade == "" || len(o.Pros) == 0 || len(o.Cons) == 0 || len(o.Pros) > 3 || len(o.Cons) > 3 {
		t.Fatalf("overall %+v", o)
	}
	for _, c := range o.Cons {
		if !strings.Contains(plain, c) {
			t.Errorf("con %q not in card", c)
		}
	}
}

func TestPlainModeHasNoEscapesOrBoxes(t *testing.T) {
	ui.Setup(ui.Resolved{})
	r := fixture()
	var b bytes.Buffer
	for _, tb := range r.Tables() {
		tb.Text(&b)
	}
	r.WriteVerdict(&b, false)
	r.WritePlainSummary(&b, false)
	s := b.String()
	if strings.ContainsAny(s, "\x1b╭╮╰╯▰") {
		t.Fatal("plain output must stay escape- and box-free")
	}
	for _, want := range []string{"Verdict", "Overall " + r.Overall.Grade, "  + ", "  - ", "Frankfurt"} {
		if !strings.Contains(s, want) {
			t.Errorf("plain output lacks %q", want)
		}
	}
}

func TestOverall(t *testing.T) {
	g := func(gs ...string) string {
		var bs []Badge
		for _, x := range gs {
			bs = append(bs, Badge{Grade: x})
		}
		return Overall(bs)
	}
	for want, in := range map[string][]string{"A": {"A", "A", "A+"}, "A+": {"A+", "A+"}, "B": {"A", "B", "B"}, "C": {"A", "A", "A", "F"}, "?": {"?"}, "D": {"D", "D", "C"}} {
		if got := g(in...); got != want {
			t.Errorf("%v: got %s want %s", in, got, want)
		}
	}
}

func TestJSONAndMarkdownKeepWorking(t *testing.T) {
	ui.Setup(ui.Resolved{Color: true, Fancy: true, Profile: termenv.TrueColor}) // colors must never leak into files
	defer ui.Setup(ui.Resolved{})
	r := fixture()
	var j bytes.Buffer
	if err := r.WriteJSON(&j); err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(j.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	ov, _ := m["overall"].(map[string]any)
	if m["schema_version"].(float64) != 1 || ov == nil || ov["grade"] == "" {
		t.Fatalf("json overall: %v", m["overall"])
	}
	if strings.Contains(j.String(), "\x1b") {
		t.Fatal("ANSI in JSON")
	}
	var md bytes.Buffer
	r.WriteMarkdown(&md)
	s := md.String()
	if strings.Contains(s, "\x1b") || !strings.Contains(s, "**Overall: ") || !strings.Contains(s, "| area | grade | summary |") {
		t.Fatalf("markdown: %s", s[:200])
	}
}

func TestPerCoreFreqVerboseThreshold(t *testing.T) {
	defer ui.Setup(ui.Resolved{})
	ui.Setup(ui.Resolved{Color: false, Fancy: true})
	r := fixture()
	r.CPU.CoreFreqs = nil
	for i := 0; i < 32; i++ {
		r.CPU.CoreFreqs = append(r.CPU.CoreFreqs, cpubench.CoreFreq{Core: i, StartMHz: 4300, EndMHz: 3900})
	}
	normal := r.PrettyVerbose(96, false, "cpu")
	if strings.Contains(normal, "c31:") || !strings.Contains(normal, "--verbose for per-core") {
		t.Fatalf("32 cores without verbose should collapse:\n%s", normal)
	}
	verbose := r.PrettyVerbose(96, true, "cpu")
	if !strings.Contains(verbose, "c31:") || !strings.Contains(verbose, "frequency (MHz, stress start -> end") {
		t.Fatalf("32 cores with verbose should expand:\n%s", verbose)
	}
}
