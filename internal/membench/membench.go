// Package membench measures RAM: STREAM-style read / write / copy bandwidth
// over a thread ladder (1, 2, 4 … all threads, pinned to cores), random-access
// latency (idle and under background load, with percentiles), random access
// with several chains in flight (MLP), the NUMA node→node matrix, efficiency
// against the theoretical bandwidth of the DIMMs, and heuristic signs of RAM
// oversell on the host (balloon, page-touch stalls, steal, page sharing).
//
// Everything is plain Go without cgo: big buffers are anonymous mmaps outside
// the Go heap (the GC never scans or moves them), each bandwidth worker is a
// goroutine locked to an OS thread pinned to its own core and works on its own
// slice that it faulted in itself (NUMA-local first touch), and throughput is
// counted over a fixed time window so a single descheduled thread cannot drag
// the whole figure down.
package membench

import (
	"context"
	"fmt"
	"runtime"
	"runtime/debug"
	"sync/atomic"
	"time"

	"github.com/PalMeany/tested-cli/internal/cpubench"
)

// Options controls the run.
type Options struct {
	Full      bool   // longer windows, the whole thread ladder, loaded latency (full / long profiles)
	Long      bool   // long profile: longer page-sharing pause
	FreeBytes uint64 // available RAM; the bandwidth buffer never exceeds 25% of it
	RAMTotal  uint64 // installed RAM as the OS sees it (MemTotal)
	Threads   int    // 0 = all CPUs this process may run on
	Virt      string // sysinfo virtualization kind ("KVM", "bare metal", "LXC" …)
	MaxPct    int    // touch-test cap in % of available RAM: 0 = profile default (25 quick, 75 full), <0 = skip
	Progress  func(string)
}

// BW is one bandwidth kernel: one thread, all threads and the best point of the ladder (GB/s, 1e9 bytes).
type BW struct {
	Kernel      string  `json:"kernel"` // read, write, copy
	Single      float64 `json:"single_gbps"`
	Multi       float64 `json:"multi_gbps,omitempty"` // all threads
	Scaling     float64 `json:"scaling,omitempty"`    // peak ÷ single (×)
	CV          float64 `json:"single_cv,omitempty"`  // window-to-window variation of the single-thread run, %
	Peak        float64 `json:"peak_gbps,omitempty"`
	PeakThreads int     `json:"peak_threads,omitempty"`
	SatThreads  int     `json:"saturation_threads,omitempty"` // fewest threads reaching 90% of the peak
}

// Step is one rung of the thread ladder.
type Step struct {
	Threads int     `json:"threads"`
	Read    float64 `json:"read_gbps"`
	Write   float64 `json:"write_gbps"`
	Copy    float64 `json:"copy_gbps"`
}

// Lat is the average dependent-load latency for a working set.
type Lat struct {
	Bytes int64   `json:"bytes"`
	Label string  `json:"label"` // L1, L2, L3, RAM
	NS    float64 `json:"ns"`
}

// Dist is a latency distribution: percentiles of short timed samples of dependent loads.
type Dist struct {
	P50   float64 `json:"p50_ns"`
	P95   float64 `json:"p95_ns"`
	P99   float64 `json:"p99_ns"`
	Batch int     `json:"loads_per_sample"`
}

// Loaded is RAM latency while other threads stream reads at a share of the peak bandwidth.
type Loaded struct {
	LoadPct  int     `json:"load_pct"`
	LoadGBps float64 `json:"load_gbps"`
	Dist
}

// Random is single-thread random access to 64-byte lines with MLP chains in flight.
type Random struct {
	Mode string  `json:"mode"` // read, write (read-modify-write), mix70 (70% read), mix50
	MLP  int     `json:"mlp"`
	NS   float64 `json:"ns_per_access"`
	GBps float64 `json:"gbps"` // 64 B per access
}

// NUMA is the node→node matrix (CPU node rows, memory node columns).
type NUMA struct {
	Nodes    int         `json:"nodes"`
	CPUNodes []int       `json:"cpu_nodes,omitempty"`
	MemNodes []int       `json:"mem_nodes,omitempty"`
	BW       [][]float64 `json:"read_gbps,omitempty"`
	Lat      [][]float64 `json:"latency_ns,omitempty"`
	Placed   string      `json:"placement,omitempty"` // mbind, first-touch
	Note     string      `json:"note,omitempty"`
}

// Theory is the theoretical DRAM bandwidth from SMBIOS (channels × MT/s × bus width).
type Theory struct {
	Channels int     `json:"channels"`
	MTs      int     `json:"mts"`
	Width    int     `json:"width_bits"`
	Type     string  `json:"type,omitempty"`
	DIMMs    int     `json:"dimms"`
	GBps     float64 `json:"gbps"`
	EffPct   float64 `json:"efficiency_pct,omitempty"` // peak read ÷ theoretical
}

// Result is the Memory section of the report.
type Result struct {
	BufferBytes int64     `json:"buffer_bytes"`
	Threads     int       `json:"threads"`
	Pinned      bool      `json:"pinned"`
	Read        *BW       `json:"read,omitempty"`
	Write       *BW       `json:"write,omitempty"`
	Copy        *BW       `json:"copy,omitempty"`
	Ladder      []Step    `json:"ladder,omitempty"`
	LatencyNS   float64   `json:"latency_ns,omitempty"` // mean random access on the big buffer
	LatDist     *Dist     `json:"latency_dist,omitempty"`
	Levels      []Lat     `json:"latency_levels,omitempty"`
	Loaded      []Loaded  `json:"loaded_latency,omitempty"`
	Random      []Random  `json:"random,omitempty"`
	NUMA        *NUMA     `json:"numa,omitempty"`
	Theory      *Theory   `json:"theory,omitempty"`
	Oversell    *Oversell `json:"oversell,omitempty"`
	StealPct    float64   `json:"steal_pct,omitempty"` // CPU steal over the whole memory test
	Error       string    `json:"error,omitempty"`
	Warnings    []string  `json:"warnings,omitempty"`
}

// sink keeps loop results observable so the compiler cannot eliminate them.
var sink atomic.Uint64

const (
	minBuf = 64 << 20
	line   = 8 // uint64 words per 64-byte cache line
)

// BufferSize picks the bandwidth buffer: 512 MiB (quick) or 1 GiB (full),
// at most 25% of free RAM, at least 64 MiB, rounded to 1 MiB.
func BufferSize(full bool, free uint64) int64 {
	want := int64(512 << 20)
	if full {
		want = 1 << 30
	}
	if free > 0 {
		if q := int64(free / 4); q < want {
			want = q
		}
	}
	if want < minBuf {
		want = minBuf
	}
	return want &^ (1<<20 - 1)
}

// Ladder returns the thread counts to test: 1, 2, 4, 8 … and n (quick: 1 and n).
func Ladder(n int, full bool) []int {
	if n <= 1 {
		return []int{1}
	}
	if !full {
		return []int{1, n}
	}
	var out []int
	for t := 1; t < n; t *= 2 {
		out = append(out, t)
	}
	return append(out, n)
}

// Run measures memory. It never panics; failures land in Error.
func Run(ctx context.Context, o Options) (res *Result) {
	res = &Result{}
	defer func() {
		if p := recover(); p != nil {
			res.Error = fmt.Sprint("memory test failed: ", p)
		}
		runtime.GC()
		debug.FreeOSMemory()
	}()
	cpu0 := cpubench.ReadTimes()
	defer func() {
		if u := cpubench.Delta(cpu0, cpubench.ReadTimes()); u.OK {
			res.StealPct = round(u.Steal, 1)
		}
	}()
	allowed := allowedCPUs()
	threads := o.Threads
	if threads <= 0 || threads > len(allowed) {
		threads = len(allowed)
	}
	if threads <= 0 {
		threads = runtime.NumCPU()
	}
	order := cpuOrder(allowed)
	res.Threads = threads
	prog := o.Progress
	if prog == nil {
		prog = func(string) {}
	}
	size := BufferSize(o.Full, o.FreeBytes)
	if o.FreeBytes > 0 && uint64(size) > o.FreeBytes/4 {
		res.Warnings = append(res.Warnings, fmt.Sprintf("low free RAM: %d MiB buffer may fit in a large L3 cache", size>>20))
	}
	res.BufferBytes = size

	// 1. bandwidth over the thread ladder
	win, nwin := 100*time.Millisecond, 3
	if o.Full {
		win, nwin = 150*time.Millisecond, 4
	}
	res.Pinned = canPin
	for _, n := range Ladder(threads, o.Full) {
		if ctx.Err() != nil {
			return res
		}
		prog(fmt.Sprintf("bandwidth · %d thread%s", n, plural(n)))
		st, pinned, err := ladderStep(ctx, size, n, order, win, nwin)
		if err != nil {
			res.Error = err.Error()
			return res
		}
		if !pinned {
			res.Pinned = false
		}
		res.Ladder = append(res.Ladder, st.Step)
		if n == 1 {
			res.Read = &BW{Kernel: "read", CV: round(cv(st.rates[0]), 1)}
			res.Write = &BW{Kernel: "write", CV: round(cv(st.rates[1]), 1)}
			res.Copy = &BW{Kernel: "copy", CV: round(cv(st.rates[2]), 1)}
		}
	}
	summarize(res)

	// 2. latency: cache levels, then RAM with percentiles
	latDur := 600 * time.Millisecond
	if o.Full {
		latDur = 2 * time.Second
	}
	chaseBytes := min(size/2, 256<<20)
	if size < 2*minBuf {
		chaseBytes = size
	}
	cb, err := mapMem(chaseBytes)
	if err != nil {
		res.Error = "map latency buffer: " + err.Error()
		return res
	}
	defer unmapMem(cb)
	var starts []uint64
	onCPU(order, 0, func() {
		levels := []struct {
			label string
			bytes int64
		}{{"L1", 16 << 10}, {"L2", 256 << 10}, {"L3", 4 << 20}, {"RAM", chaseBytes}}
		for _, l := range levels {
			if ctx.Err() != nil {
				return
			}
			prog(fmt.Sprintf("random access latency · %s", sizeLabel(l.bytes)))
			d := latDur / 4
			if l.label == "RAM" {
				d = latDur / 2
			}
			var ns float64
			if l.label == "RAM" {
				starts = buildCycle(cb)
				ns = walk(ctx, cb, 0, d)
			} else {
				ns = chase(ctx, cb[:l.bytes/8], d)
			}
			res.Levels = append(res.Levels, Lat{Bytes: l.bytes, Label: l.label, NS: round(ns, 1)})
			if l.label == "RAM" {
				res.LatencyNS = round(ns, 1)
				prog("latency percentiles")
				res.LatDist = chaseDist(ctx, cb, 0, ns, latDur/2)
			}
		}
	})

	// 3. random access with several chains in flight (chase buffer already holds one cycle)
	if ctx.Err() == nil {
		prog("random read/write · MLP 1/4/16")
		rd := 60 * time.Millisecond
		if o.Full {
			rd = 200 * time.Millisecond
		}
		onCPU(order, 0, func() { res.Random = randomSuite(ctx, cb, starts, rd) })
	}

	// 4. latency under background bandwidth load (full / long)
	if o.Full && ctx.Err() == nil {
		if threads < 2 {
			res.Warnings = append(res.Warnings, "loaded latency needs 2+ threads")
		} else {
			res.Loaded = loadedLatency(ctx, cb, starts, size-chaseBytes, threads, order, prog)
		}
	}
	unmapMem(cb)
	cb = nil

	// 5. NUMA
	if ctx.Err() == nil {
		res.NUMA = numaMatrix(ctx, allowed, o.Full, prog)
	}

	// 6. theoretical bandwidth
	if t := theoretical(); t != nil {
		if res.Read != nil && res.Read.Peak > 0 && t.GBps > 0 {
			t.EffPct = round(res.Read.Peak/t.GBps*100, 1)
		}
		res.Theory = t
	}

	// 7. oversell heuristics (touch test is the heavy part)
	if ctx.Err() == nil {
		readRef := 0.0
		if res.Read != nil {
			readRef = res.Read.Single
		}
		res.Oversell = oversell(ctx, o, readRef, prog)
	}
	return res
}

// summarize fills Read/Write/Copy single, multi, peak and saturation from the ladder.
func summarize(res *Result) {
	if len(res.Ladder) == 0 || res.Read == nil {
		return
	}
	get := []func(Step) float64{
		func(s Step) float64 { return s.Read },
		func(s Step) float64 { return s.Write },
		func(s Step) float64 { return s.Copy },
	}
	for i, bw := range []*BW{res.Read, res.Write, res.Copy} {
		first, last := res.Ladder[0], res.Ladder[len(res.Ladder)-1]
		bw.Single = get[i](first)
		if last.Threads > 1 {
			bw.Multi = get[i](last)
		}
		for _, s := range res.Ladder {
			if v := get[i](s); v > bw.Peak {
				bw.Peak, bw.PeakThreads = v, s.Threads
			}
		}
		for _, s := range res.Ladder {
			if get[i](s) >= 0.9*bw.Peak {
				bw.SatThreads = s.Threads
				break
			}
		}
		if bw.Single > 0 && last.Threads > 1 {
			bw.Scaling = round(bw.Peak/bw.Single, 2)
		}
	}
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}
