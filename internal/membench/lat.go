package membench

import (
	"context"
	"fmt"
	"math/rand/v2"
	"sort"
	"sync/atomic"
	"time"
)

// chains is how many evenly spaced entry points of the cycle buildCycle returns (max MLP).
const chains = 16

// buildCycle links the cache lines of b into one random cycle (every load
// depends on the previous one and the prefetchers cannot guess the next line)
// and returns `chains` start points evenly spaced along it.
func buildCycle(b []uint64) []uint64 {
	lines := len(b) / line
	if lines < 2 {
		return nil
	}
	perm := make([]uint32, lines)
	for i := range perm {
		perm[i] = uint32(i)
	}
	r := rand.New(rand.NewPCG(uint64(lines), 0x7e57ed))
	for i := lines - 1; i > 0; i-- { // Sattolo
		j := r.IntN(i)
		perm[i], perm[j] = perm[j], perm[i]
	}
	for i := 0; i < lines; i++ {
		b[int(perm[i])*line] = uint64(perm[(i+1)%lines]) * line
	}
	starts := make([]uint64, chains)
	for c := range starts {
		starts[c] = uint64(perm[c*lines/chains]) * line
	}
	return starts
}

// chase builds a cycle over b and follows it for about d. Returns ns per load.
func chase(ctx context.Context, b []uint64, d time.Duration) float64 {
	if buildCycle(b) == nil {
		return 0
	}
	return walk(ctx, b, 0, d)
}

func walk(ctx context.Context, b []uint64, p uint64, d time.Duration) float64 {
	const step = 1 << 14
	for i := 0; i < step; i++ { // warm up TLB/caches for small sets
		p = b[p]
	}
	var steps int
	start := time.Now()
	for time.Since(start) < d && ctx.Err() == nil {
		for i := 0; i < step; i += 4 {
			p = b[p]
			p = b[p]
			p = b[p]
			p = b[p]
		}
		steps += step
	}
	el := time.Since(start)
	sink.Add(p)
	if steps == 0 {
		return 0
	}
	return float64(el.Nanoseconds()) / float64(steps)
}

// timerCost is the median cost of one time.Now()+time.Since pair in ns.
func timerCost() float64 {
	xs := make([]float64, 0, 201)
	for i := 0; i < 201; i++ {
		t := time.Now()
		xs = append(xs, float64(time.Since(t).Nanoseconds()))
	}
	sort.Float64s(xs)
	return xs[len(xs)/2]
}

// chaseDist samples the latency of an existing cycle in b: each sample times a
// short batch of dependent loads (batch sized so the clock costs <3% of it).
func chaseDist(ctx context.Context, b []uint64, p uint64, meanNS float64, d time.Duration) *Dist {
	if meanNS <= 0 || len(b) < 2*line {
		return nil
	}
	tc := timerCost()
	batch := int(tc*40/meanNS) + 1
	batch = min(max(batch, 16), 4096)
	batch = (batch + 3) &^ 3
	var xs []float64
	for i := 0; i < 1<<12; i++ {
		p = b[p]
	}
	start := time.Now()
	for time.Since(start) < d && ctx.Err() == nil && len(xs) < 1<<21 {
		t := time.Now()
		for i := 0; i < batch; i += 4 {
			p = b[p]
			p = b[p]
			p = b[p]
			p = b[p]
		}
		el := float64(time.Since(t).Nanoseconds()) - tc
		xs = append(xs, max(el, 0)/float64(batch))
	}
	sink.Add(p)
	if len(xs) < 10 {
		return nil
	}
	sort.Float64s(xs)
	return &Dist{P50: round(pctl(xs, 50), 1), P95: round(pctl(xs, 95), 1), P99: round(pctl(xs, 99), 1), Batch: batch}
}

// write patterns over 10 rounds: bit r set = round r writes
var randModes = []struct {
	name string
	mask uint16
}{
	{"read", 0},
	{"write", 0x3ff},
	{"mix70", 0b0001001001}, // 3 of 10 rounds write: 70/30
	{"mix50", 0b0101010101},
}

// randomSuite runs random 64-byte accesses with 1, 4 and 16 independent chains.
func randomSuite(ctx context.Context, b []uint64, starts []uint64, d time.Duration) []Random {
	if len(starts) < chains {
		return nil
	}
	var out []Random
	for _, m := range randModes {
		for _, k := range []int{1, 4, 16} {
			if ctx.Err() != nil {
				return out
			}
			ns := walkMLP(ctx, b, starts, k, m.mask, d)
			if ns <= 0 {
				continue
			}
			out = append(out, Random{Mode: m.name, MLP: k, NS: round(ns, 2), GBps: round(64/ns, 2)})
		}
	}
	return out
}

// walkMLP follows k chains of the cycle at once (k loads in flight) and returns
// ns per access. Rounds whose bit is set in mask also store into the line just
// loaded (read-modify-write: the line comes back dirty and must be written back).
func walkMLP(ctx context.Context, b []uint64, starts []uint64, k int, mask uint16, d time.Duration) float64 {
	var ps [chains]uint64
	copy(ps[:k], starts[:k])
	var steps int
	start := time.Now()
	for time.Since(start) < d && ctx.Err() == nil {
		for r := 0; r < 1000; r++ {
			if mask>>(r%10)&1 == 1 {
				for c := 0; c < k; c++ {
					p := ps[c]
					nx := b[p]
					b[p+1] = nx
					ps[c] = nx
				}
			} else {
				for c := 0; c < k; c++ {
					ps[c] = b[ps[c]]
				}
			}
		}
		steps += 1000 * k
	}
	el := time.Since(start)
	for c := 0; c < k; c++ {
		sink.Add(ps[c])
	}
	if steps == 0 {
		return 0
	}
	return float64(el.Nanoseconds()) / float64(steps)
}

// loadedLatency measures RAM latency on cpu order[0] while threads-1 other
// pinned threads stream reads over their own buffer at 0/25/50/75/100% of the
// bandwidth they reach flat out.
func loadedLatency(ctx context.Context, cb []uint64, starts []uint64, loadBytes int64, threads int, order []int, prog func(string)) []Loaded {
	loadBytes = min(max(loadBytes, minBuf), 1<<30)
	nl := threads - 1
	p, err := newPool(nl, order[1:], loadBytes, nil)
	if err != nil {
		return nil
	}
	defer p.close()
	p.blk = min(p.blk, 256<<10/8) // finer blocks pace smoother
	if len(starts) == 0 {
		return nil
	}
	mean := 0.0
	onCPU(order, 0, func() { mean = walk(ctx, cb, starts[0], 200*time.Millisecond) })
	d := 800 * time.Millisecond
	run := func(pct int, perWorker float64) Loaded {
		prog(fmt.Sprintf("loaded latency · %d%% load", pct))
		l := Loaded{LoadPct: pct}
		var stop atomic.Bool
		gb := make(chan float64, 1)
		if pct > 0 {
			go func() { gb <- p.window(kRead, 0, perWorker, &stop) }()
			time.Sleep(30 * time.Millisecond)
		}
		onCPU(order, 0, func() {
			if dd := chaseDist(ctx, cb, starts[0], mean, d); dd != nil {
				l.Dist = *dd
			}
		})
		if pct > 0 {
			stop.Store(true)
			l.LoadGBps = round(<-gb, 2)
		}
		return l
	}
	full := run(100, 0)
	out := []Loaded{run(0, 0)}
	if full.LoadGBps > 0 {
		for _, pct := range []int{25, 50, 75} {
			if ctx.Err() != nil {
				break
			}
			out = append(out, run(pct, float64(pct)/100*full.LoadGBps*1e9/float64(nl)))
		}
	}
	return append(out, full)
}
