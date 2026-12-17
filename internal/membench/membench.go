// Package membench measures RAM bandwidth (STREAM-style read / write / copy,
// one thread and all threads) and random-access latency (pointer chasing).
//
// Everything is plain Go: buffers are []uint64 far larger than any L3, the
// read loop folds every word into a sink so the compiler cannot drop it, and
// each figure is the best pass (as STREAM reports) with the pass-to-pass
// variation kept for context.
package membench

import (
	"context"
	"fmt"
	"math"
	"math/rand/v2"
	"runtime"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"
)

// Options controls the run.
type Options struct {
	Full      bool   // longer passes and a bigger buffer (full / long profiles)
	FreeBytes uint64 // available RAM; the buffer never exceeds 25% of it
	Threads   int    // 0 = runtime.NumCPU()
	Progress  func(string)
}

// BW is one bandwidth kernel measured on one thread and on all threads (GB/s, 1e9 bytes).
type BW struct {
	Kernel  string  `json:"kernel"` // read, write, copy
	Single  float64 `json:"single_gbps"`
	Multi   float64 `json:"multi_gbps,omitempty"`
	Scaling float64 `json:"scaling,omitempty"`   // multi ÷ single (×)
	CV      float64 `json:"single_cv,omitempty"` // pass-to-pass variation of the single-thread run, %
}

// Lat is the average dependent-load latency for a working set.
type Lat struct {
	Bytes int64   `json:"bytes"`
	Label string  `json:"label"` // L1, L2, L3, RAM
	NS    float64 `json:"ns"`
}

// Result is the Memory section of the report.
type Result struct {
	BufferBytes int64    `json:"buffer_bytes"`
	Threads     int      `json:"threads"`
	Read        *BW      `json:"read,omitempty"`
	Write       *BW      `json:"write,omitempty"`
	Copy        *BW      `json:"copy,omitempty"`
	LatencyNS   float64  `json:"latency_ns,omitempty"` // random access on the big buffer
	Levels      []Lat    `json:"latency_levels,omitempty"`
	Error       string   `json:"error,omitempty"`
	Warnings    []string `json:"warnings,omitempty"`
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

// Run measures memory bandwidth and latency. It never panics; failures land in Error.
func Run(ctx context.Context, o Options) (res *Result) {
	res = &Result{}
	defer func() {
		if p := recover(); p != nil {
			res.Error = fmt.Sprint("memory test failed: ", p)
		}
	}()
	threads := o.Threads
	if threads <= 0 {
		threads = runtime.NumCPU()
	}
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
	passDur := 300 * time.Millisecond
	latDur := 600 * time.Millisecond
	if o.Full {
		passDur, latDur = 1200*time.Millisecond, 2*time.Second
	}

	prog(fmt.Sprintf("allocating %d MiB", size>>20))
	buf := make([]uint64, size/8)
	defer func() {
		buf = nil
		runtime.GC()
		debug.FreeOSMemory()
	}()
	fill(buf, 1) // fault every page in before timing

	half := len(buf) / 2
	kernels := []struct {
		name  string
		bytes int64 // bytes moved per full pass (copy counts read + write, as STREAM)
		run   func(lo, hi int)
	}{
		{"read", size, func(lo, hi int) { sink.Add(sum(buf[lo:hi])) }},
		{"write", size, func(lo, hi int) { fill(buf[lo:hi], uint64(lo)) }},
		{"copy", size, func(lo, hi int) {
			// each worker copies its slice of the first half into the matching slice of the second
			copy(buf[half+lo/2:half+hi/2], buf[lo/2:hi/2])
		}},
	}
	for _, k := range kernels {
		if ctx.Err() != nil {
			return res
		}
		bw := &BW{Kernel: k.name}
		prog(fmt.Sprintf("%s bandwidth · 1 thread", k.name))
		rates := passes(ctx, passDur, k.bytes, 1, len(buf), k.run)
		bw.Single, bw.CV = best(rates), cv(rates)
		if threads > 1 && ctx.Err() == nil {
			prog(fmt.Sprintf("%s bandwidth · %d threads", k.name, threads))
			bw.Multi = best(passes(ctx, passDur, k.bytes, threads, len(buf), k.run))
			if bw.Single > 0 {
				bw.Scaling = round(bw.Multi/bw.Single, 2)
			}
			bw.Multi = round(bw.Multi, 2)
		}
		bw.Single, bw.CV = round(bw.Single, 2), round(bw.CV, 1)
		switch k.name {
		case "read":
			res.Read = bw
		case "write":
			res.Write = bw
		case "copy":
			res.Copy = bw
		}
	}

	// latency: small working sets (cache levels), then a large one in RAM
	levels := []struct {
		label string
		bytes int64
	}{{"L1", 16 << 10}, {"L2", 256 << 10}, {"L3", 4 << 20}, {"RAM", min(size, 256<<20)}}
	for _, l := range levels {
		if ctx.Err() != nil {
			return res
		}
		prog(fmt.Sprintf("random access latency · %s", sizeLabel(l.bytes)))
		d := latDur / 4
		if l.label == "RAM" {
			d = latDur
		}
		ns := chase(ctx, buf[:l.bytes/8], d)
		res.Levels = append(res.Levels, Lat{Bytes: l.bytes, Label: l.label, NS: round(ns, 1)})
		if l.label == "RAM" {
			res.LatencyNS = round(ns, 1)
		}
	}
	return res
}

// passes runs full passes over buf[0:n] split across `workers` goroutines until
// d elapses (at least 3 passes) and returns GB/s for each pass.
func passes(ctx context.Context, d time.Duration, bytes int64, workers, n int, run func(lo, hi int)) []float64 {
	var rates []float64
	start := time.Now()
	for len(rates) < 3 || time.Since(start) < d {
		if ctx.Err() != nil || len(rates) >= 200 {
			break
		}
		t := time.Now()
		if workers == 1 {
			run(0, n)
		} else {
			parallel(workers, n, run)
		}
		el := time.Since(t).Seconds()
		if el > 0 {
			rates = append(rates, float64(bytes)/el/1e9)
		}
	}
	return rates
}

// parallel splits [0,n) into line-aligned chunks and runs them at once, each on a locked OS thread.
func parallel(workers, n int, run func(lo, hi int)) {
	chunk := (n / workers) &^ (2*line - 1)
	var ready, wg sync.WaitGroup
	gate := make(chan struct{})
	ready.Add(workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		lo, hi := i*chunk, (i+1)*chunk
		if i == workers-1 {
			hi = n &^ (2*line - 1)
		}
		go func() {
			defer wg.Done()
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()
			ready.Done()
			<-gate
			run(lo, hi)
		}()
	}
	ready.Wait()
	close(gate)
	wg.Wait()
}

// sum reads every word with four independent accumulators.
func sum(b []uint64) uint64 {
	var s0, s1, s2, s3 uint64
	i := 0
	for ; i+8 <= len(b); i += 8 {
		c := b[i : i+8 : i+8]
		s0 += c[0] + c[4]
		s1 += c[1] + c[5]
		s2 += c[2] + c[6]
		s3 += c[3] + c[7]
	}
	for ; i < len(b); i++ {
		s0 += b[i]
	}
	return s0 + s1 + s2 + s3
}

// fill writes every word (ordinary stores, like STREAM's scale/fill without non-temporal hints).
func fill(b []uint64, v uint64) {
	i := 0
	for ; i+8 <= len(b); i += 8 {
		c := b[i : i+8 : i+8]
		c[0], c[1], c[2], c[3] = v, v, v, v
		c[4], c[5], c[6], c[7] = v, v, v, v
	}
	for ; i < len(b); i++ {
		b[i] = v
	}
}

// chase builds a random cyclic permutation of the cache lines in b (Sattolo) and
// follows it for about d; every load depends on the previous one. Returns ns per load.
func chase(ctx context.Context, b []uint64, d time.Duration) float64 {
	lines := len(b) / line
	if lines < 2 {
		return 0
	}
	perm := make([]uint32, lines)
	for i := range perm {
		perm[i] = uint32(i)
	}
	r := rand.New(rand.NewPCG(uint64(lines), 0x7e57ed))
	for i := lines - 1; i > 0; i-- { // Sattolo: one single cycle through every line
		j := r.IntN(i)
		perm[i], perm[j] = perm[j], perm[i]
	}
	for i := 0; i < lines; i++ {
		b[int(perm[i])*line] = uint64(perm[(i+1)%lines]) * line
	}
	perm = nil
	const step = 1 << 16
	p := uint64(0)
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

func best(xs []float64) float64 {
	m := 0.0
	for _, x := range xs {
		m = math.Max(m, x)
	}
	return m
}

// cv is the coefficient of variation in % (passes after the first, which warms up).
func cv(xs []float64) float64 {
	if len(xs) > 3 {
		xs = xs[1:]
	}
	if len(xs) < 2 {
		return 0
	}
	var s float64
	for _, x := range xs {
		s += x
	}
	m := s / float64(len(xs))
	var v float64
	for _, x := range xs {
		v += (x - m) * (x - m)
	}
	if m == 0 {
		return 0
	}
	return math.Sqrt(v/float64(len(xs)-1)) / m * 100
}

func round(v float64, d int) float64 {
	p := math.Pow(10, float64(d))
	return math.Round(v*p) / p
}

func sizeLabel(b int64) string {
	switch {
	case b >= 1<<30 && b%(1<<30) == 0:
		return fmt.Sprintf("%d GiB", b>>30)
	case b >= 1<<20:
		return fmt.Sprintf("%d MiB", b>>20)
	}
	return fmt.Sprintf("%d KiB", b>>10)
}

// SizeLabel formats a working-set size (16 KiB, 4 MiB, 1 GiB).
func SizeLabel(b int64) string { return sizeLabel(b) }
