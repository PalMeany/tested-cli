package membench

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"
)

// Oversell is a heuristic read on whether the host has promised more RAM than
// it has (overcommit via balloon, host swap, page sharing). It reports signs,
// never proof: every signal has innocent explanations on its own.
type Oversell struct {
	Level      string   `json:"level"` // none, signs, strong, n/a
	Score      int      `json:"score"`
	Signals    []Signal `json:"signals,omitempty"`
	SlowPct    float64  `json:"slow_pct"` // share of the touched memory that answered slowly
	Touch      *Touch   `json:"touch,omitempty"`
	Share      *Share   `json:"page_sharing,omitempty"`
	Balloon    *Balloon `json:"balloon,omitempty"`
	MemTotal   uint64   `json:"mem_total_bytes,omitempty"`
	Claimed    uint64   `json:"claimed_bytes,omitempty"` // installed RAM from SMBIOS or memory blocks
	ClaimedSrc string   `json:"claimed_source,omitempty"`
	Crash      uint64   `json:"crashkernel_bytes,omitempty"`
	SwapTotal  uint64   `json:"swap_total_bytes,omitempty"`
	SwapUsed   uint64   `json:"swap_used_bytes,omitempty"`
	StealPct   float64  `json:"steal_pct"` // CPU steal during the touch test
	Note       string   `json:"note,omitempty"`
}

// Signal is one piece of evidence. Weight: 0 info, 1 weak, 2 medium, 4 strong.
type Signal struct {
	Weight int    `json:"weight"`
	Text   string `json:"text"`
}

// Touch is the page-touch test: fault in a large share of free RAM, then read it back.
type Touch struct {
	Bytes      int64   `json:"bytes"`
	Avail      uint64  `json:"available_bytes"`
	Limit      string  `json:"limited_by"` // MemAvailable or cgroup
	PctOfAvail float64 `json:"pct_of_available"`
	TargetPct  int     `json:"target_pct"`
	Stopped    string  `json:"stopped,omitempty"` // why it stopped short of the target
	Seconds    float64 `json:"seconds"`
	Blocks     int     `json:"blocks"`        // 1 MiB blocks touched
	ReBlocks   int     `json:"reread_blocks"` // 1 MiB blocks read back (fewer if the re-read hit its time cap)

	FirstGBps  float64 `json:"first_touch_gbps"`
	FirstP50   float64 `json:"first_p50_us"` // per 1 MiB block
	FirstP99   float64 `json:"first_p99_us"`
	FirstMax   float64 `json:"first_max_us"`
	FirstSlow  int     `json:"first_slow_blocks"`
	ReGBps     float64 `json:"reread_gbps"`
	ReP50      float64 `json:"reread_p50_us"`
	ReP99      float64 `json:"reread_p99_us"`
	ReMax      float64 `json:"reread_max_us"`
	ReSlow     int     `json:"reread_slow_blocks"`  // over max(10× expected, 1 ms): includes short pauses
	ReHeavy    int     `json:"reread_heavy_blocks"` // also over reHeavyUS: what host swap looks like
	SlowBlocks int     `json:"slow_blocks"`         // slow in either pass
	// HeavyBlocks: first-touch stall or heavy re-read block (re-read pauses under reHeavyUS left out)
	HeavyBlocks int `json:"heavy_blocks"`

	GuestSwapMB  float64 `json:"guest_swap_out_mb,omitempty"`
	GuestReclaim bool    `json:"guest_direct_reclaim,omitempty"`
}

// Share compares rewriting identical pages with rewriting unique ones: if the
// host merged the identical pages (KSM / transparent page sharing) every write
// takes a copy-on-write fault on the host.
type Share struct {
	Bytes    int64   `json:"bytes_each"`
	PauseSec float64 `json:"pause_sec"`
	SameUS   float64 `json:"same_us_per_mib"`
	UniqUS   float64 `json:"unique_us_per_mib"`
	Ratio    float64 `json:"ratio"`
}

// Balloon describes a memory balloon driver in the guest.
type Balloon struct {
	Driver        string   `json:"driver"`
	Features      []string `json:"features,omitempty"`
	InflatedBytes int64    `json:"inflated_bytes,omitempty"`
}

// Labels for Level.
func (o *Oversell) Label() string {
	switch o.Level {
	case "none":
		return "no signs"
	case "signs":
		return "some signs"
	case "strong":
		return "strong signs"
	}
	return "n/a"
}

const mib = 1 << 20

// touchOpts sizes the touch test per profile.
type touchOpts struct {
	pct     int
	budget  time.Duration // first-touch pass time cap
	share   int64         // bytes of each page-sharing region
	pause   time.Duration // minimum time between filling and rewriting the sharing regions
	reserve uint64        // MemAvailable never drops below this
	readRef float64       // single-thread read GB/s from the bandwidth test (0 = unknown)
}

func touchPlan(o Options) touchOpts {
	t := touchOpts{pct: 25, budget: 3 * time.Second, share: 64 * mib, pause: time.Second}
	if o.Full {
		t.pct, t.budget, t.share, t.pause = 75, 12*time.Second, 128*mib, 3*time.Second
	}
	if o.Long {
		t.budget, t.pause = 20*time.Second, 10*time.Second
	}
	if o.MaxPct > 0 {
		t.pct = min(o.MaxPct, 90)
	}
	if o.MaxPct < 0 {
		t.pct = 0
	}
	t.reserve = max(256*mib, o.RAMTotal/20)
	return t
}

// touchBlock writes one word per 64-byte line (every line of every page is
// dirtied, each page gets unique content) and returns µs.
func touchBlock(b []uint64, v uint64) float64 {
	t := time.Now()
	for i := 0; i < len(b); i += line {
		b[i] = v + uint64(i)
	}
	return float64(time.Since(t).Nanoseconds()) / 1e3
}

// readBlock reads one word per line and returns µs.
func readBlock(b []uint64) float64 {
	t := time.Now()
	var s uint64
	for i := 0; i < len(b); i += line {
		s += b[i]
	}
	el := float64(time.Since(t).Nanoseconds()) / 1e3
	sink.Add(s)
	return el
}

const pageWords = 4096 / 8

// fillPages fills b with one fixed page pattern; unique also stamps the page number into word 0.
func fillPages(b []uint64, unique bool) {
	for i := 0; i < pageWords && i < len(b); i++ {
		b[i] = 0x5a5a5a5a5a5a5a5a ^ uint64(i)*0x9e3779b97f4a7c15
	}
	for off := pageWords; off+pageWords <= len(b); off += pageWords {
		copy(b[off:off+pageWords], b[:pageWords])
	}
	if unique {
		for off := 0; off < len(b); off += pageWords {
			b[off] = uint64(off) ^ 0xc0ffee
		}
	}
}

// rewritePages stores one word into every page, timed per 1 MiB block; returns the median µs.
func rewritePages(b []uint64, v uint64) float64 {
	var xs []float64
	for lo := 0; lo+mib/8 <= len(b); lo += mib / 8 {
		t := time.Now()
		for off := lo; off < lo+mib/8; off += pageWords {
			b[off+1] = v
		}
		xs = append(xs, float64(time.Since(t).Nanoseconds())/1e3)
	}
	sort.Float64s(xs)
	return pctl(xs, 50)
}

// slowMask marks blocks slower than a limit: 10× the expected µs per MiB when
// ref > 0 (but at least lo), else 10× the median clamped to [lo, hi] — the clamp
// keeps a host that is slow everywhere from hiding behind its own median.
func slowMask(xs []float64, ref, lo, hi float64) ([]bool, float64, float64, float64) {
	if len(xs) == 0 {
		return nil, 0, 0, 0
	}
	s := append([]float64(nil), xs...)
	sort.Float64s(s)
	p50, p99, mx := pctl(s, 50), pctl(s, 99), s[len(s)-1]
	lim := min(max(10*p50, lo), hi)
	if ref > 0 {
		lim = max(10*ref, lo)
	}
	m := make([]bool, len(xs))
	for i, x := range xs {
		m[i] = x > lim
	}
	return m, p50, p99, mx
}

// reHeavyUS is the per-MiB re-read time that counts as host swap rather than a
// pause. Measured on the homelab rig (bg/tested-fp/REPORT.md): an honest guest
// re-reads every MiB in <0.1 ms; vCPU preemption on a CPU-busy host and THP /
// interrupt hiccups give isolated 1–12 ms blocks on ≤1% of MiB (a real VPS
// showed 3.8% of MiB at 1–2.3 ms with no oversell); host swap on NVMe puts
// 16–68% of MiB over 5 ms (p50 1–6 ms, p99 21–32 ms).
const reHeavyUS = 5000

// heavyMask keeps the slow re-read blocks that are also over reHeavyUS.
func heavyMask(xs []float64, slow []bool) []bool {
	m := make([]bool, len(xs))
	for i, x := range xs {
		m[i] = slow[i] && x > reHeavyUS
	}
	return m
}

func count(m []bool) int {
	n := 0
	for _, b := range m {
		if b {
			n++
		}
	}
	return n
}

// oversell gathers the signals and scores them.
func oversell(ctx context.Context, o Options, readRef float64, prog func(string)) *Oversell {
	ov := &Oversell{}
	collectOversell(ctx, ov, o, readRef, prog)
	scoreOversell(ov, o.Virt, readRef)
	return ov
}

func gib(b uint64) string { return fmt.Sprintf("%.1f GiB", float64(b)/(1<<30)) }

// scoreOversell turns the evidence into signals and a level:
// score ≥4 → strong signs, ≥2 → some signs, else no signs.
func scoreOversell(ov *Oversell, virt string, readRef float64) {
	ov.Signals = nil
	add := func(w int, f string, a ...any) { ov.Signals = append(ov.Signals, Signal{w, fmt.Sprintf(f, a...)}) }
	if b := ov.Balloon; b != nil {
		claimed := ov.Claimed
		if claimed == 0 {
			claimed = ov.MemTotal
		}
		switch {
		case b.InflatedBytes > 0 && claimed > 0 && float64(b.InflatedBytes) >= 0.05*float64(claimed):
			add(4, "balloon is inflated: %s of guest RAM taken back by the host", gib(uint64(b.InflatedBytes)))
		case b.InflatedBytes > 0:
			add(2, "balloon is inflated: %s taken back by the host", gib(uint64(b.InflatedBytes)))
		default:
			add(0, "balloon driver %s present (the host can reclaim guest RAM; not inflated now)", b.Driver)
		}
		for _, f := range b.Features {
			if f == "free_page_reporting" {
				add(0, "free page reporting on: RAM the guest frees goes back to the host (stock QEMU/Proxmox feature, not oversell by itself)")
			}
		}
	}
	if ov.Claimed > 0 && ov.MemTotal > 0 {
		deficit := float64(ov.Claimed) - float64(ov.MemTotal) - float64(ov.Crash)
		if p := deficit / float64(ov.Claimed) * 100; p >= 10 {
			w := 1
			if ov.Balloon != nil {
				w = 2
			}
			add(w, "MemTotal %s is %.0f%% below the %s in %s", gib(ov.MemTotal), p, gib(ov.Claimed), ov.ClaimedSrc)
		}
	}
	if t := ov.Touch; t != nil && t.Blocks > 0 {
		guestSwap := t.GuestSwapMB > 16
		reN := t.ReBlocks
		if reN == 0 {
			reN = t.Blocks
		}
		rePct := float64(t.ReSlow) / float64(reN) * 100
		heavyPct := float64(t.ReHeavy) / float64(reN) * 100
		firstPct := float64(t.FirstSlow) / float64(t.Blocks) * 100
		// Re-read blocks over 1 ms alone are not swap: scheduler, THP and
		// interrupts make isolated 1–3 ms pauses on honest hosts. Host swap
		// shows as blocks over reHeavyUS, or as slowness spread over a quarter
		// of the memory (fast swap device: most swapped MiB at 1–5 ms).
		reSwap := heavyPct >= 1 || rePct >= 25
		// share of the touched memory that answered slowly; first-touch stalls
		// explained by the guest's own reclaim do not count
		slowN := t.HeavyBlocks
		if reSwap {
			slowN = t.SlowBlocks
		}
		cnt := heavyPct
		if reSwap {
			cnt = rePct
		}
		ov.SlowPct = round(max(float64(slowN)/float64(t.Blocks)*100, cnt), 2)
		if t.GuestReclaim {
			ov.SlowPct = round(cnt, 2)
		}
		switch {
		case guestSwap:
			add(0, "the guest itself swapped out %.0f MiB during the test: slow blocks may be our own swap", t.GuestSwapMB)
		case heavyPct >= 5 || (rePct >= 25 && heavyPct >= 1):
			add(4, "%.1f%% of memory already written answered slowly on re-read (%.1f%% over %.0f ms, p99 %.1f ms per MiB) — host swap or reclaim", rePct, heavyPct, reHeavyUS/1e3, t.ReP99/1e3)
		case reSwap:
			add(2, "%.1f%% of memory already written answered slowly on re-read (%.1f%% over %.0f ms, max %.1f ms per MiB)", rePct, heavyPct, reHeavyUS/1e3, t.ReMax/1e3)
		case t.ReSlow > 0:
			add(0, "%d short pause(s) on re-read (%.1f%% of MiB, max %.1f ms per MiB): host scheduling or THP, too short for host swap", t.ReSlow, rePct, t.ReMax/1e3)
		}
		if !guestSwap && readRef > 0 && t.ReGBps > 0 && t.ReGBps < 0.5*readRef {
			add(2, "re-reading written memory ran at %.1f GB/s, under half the %.1f GB/s read bandwidth", t.ReGBps, readRef)
		}
		switch {
		case guestSwap:
		case t.GuestReclaim && firstPct >= 1:
			add(0, "first-touch stalls on %.1f%% of blocks, but the guest was evicting its own page cache meanwhile", firstPct)
		case firstPct >= 5:
			add(2, "first touch stalled on %.1f%% of blocks (p99 %.1f ms per MiB) — host had to find RAM", firstPct, t.FirstP99/1e3)
		case firstPct >= 1:
			add(1, "first touch stalled on %.1f%% of blocks (max %.1f ms per MiB)", firstPct, t.FirstMax/1e3)
		}
	}
	if s := ov.Share; s != nil && s.UniqUS > 0 {
		switch {
		case s.Ratio >= 5:
			add(2, "rewriting identical pages is %.1f× slower than unique ones — host page sharing (KSM/TPS)", s.Ratio)
		case s.Ratio >= 2.5:
			add(1, "rewriting identical pages is %.1f× slower than unique ones", s.Ratio)
		}
	}
	switch {
	case ov.StealPct >= 15:
		add(2, "CPU steal %.1f%% during the touch test", ov.StealPct)
	case ov.StealPct >= 5:
		add(1, "CPU steal %.1f%% during the touch test", ov.StealPct)
	}
	if ov.SwapUsed > 64*mib {
		add(0, "guest swap in use: %s of %s", gib(ov.SwapUsed), gib(ov.SwapTotal))
	}
	ov.Score = 0
	for _, s := range ov.Signals {
		ov.Score += s.Weight
	}
	switch {
	case ov.Touch == nil && ov.Balloon == nil && ov.Claimed == 0:
		ov.Level = "n/a"
	case strings.EqualFold(virt, "bare metal"):
		ov.Level = "n/a"
		if ov.Note == "" {
			ov.Note = "bare metal: no host to oversell; numbers are a baseline"
		}
	case ov.Score >= 4:
		ov.Level = "strong"
	case ov.Score >= 2:
		ov.Level = "signs"
	default:
		ov.Level = "none"
	}
	sort.SliceStable(ov.Signals, func(i, j int) bool { return ov.Signals[i].Weight > ov.Signals[j].Weight })
}
