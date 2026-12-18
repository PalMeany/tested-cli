package membench

import (
	"context"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
)

// Bandwidth kernels. Each worker owns slice b (its part of the buffer) and
// processes it block by block until the window deadline.
const (
	kRead = iota
	kWrite
	kCopy
)

var kernelNames = []string{"read", "write", "copy"}

// blockWords is the unit of work between deadline checks (4 MiB; copy moves
// 2 MiB → 2 MiB, still large enough for the runtime's non-temporal memmove path).
const blockWords = 4 << 20 / 8

// doBlock runs kernel k on block i of b and returns the bytes it moved.
func doBlock(k int, b []uint64, i int, blk int, v uint64) (int64, uint64) {
	switch k {
	case kRead:
		lo := (i * blk) % (len(b) - len(b)%blk)
		return int64(blk * 8), sum(b[lo : lo+blk])
	case kWrite:
		lo := (i * blk) % (len(b) - len(b)%blk)
		fill(b[lo:lo+blk], v)
		return int64(blk * 8), 0
	default: // copy: first half → second half, counted as read + write (STREAM)
		h := len(b) / 2
		cb := blk / 2
		lo := (i * cb) % (h - h%cb)
		copy(b[h+lo:h+lo+cb], b[lo:lo+cb])
		return int64(2 * cb * 8), 0
	}
}

type job struct {
	kernel   int
	gate     chan struct{}
	deadline *time.Time   // set by window() before the gate opens
	rate     float64      // bytes/s per worker, 0 = unlimited (loaded-latency pacing)
	stop     *atomic.Bool // optional external stop
}

type jobRes struct {
	bytes int64
	end   time.Time
}

// pool is a set of workers, each locked to an OS thread pinned to one CPU and
// owning a slice of a buffer that it faulted in itself.
type pool struct {
	n      int
	cmds   []chan job
	res    chan jobRes
	ready  sync.WaitGroup
	done   sync.WaitGroup
	pinned atomic.Int32
	buf    []uint64
	owned  bool
	blk    int
}

// newPool maps bytes (or uses buf when non-nil) and starts n workers on cpus[0..n-1].
func newPool(n int, cpus []int, bytes int64, buf []uint64) (*pool, error) {
	p := &pool{n: n, res: make(chan jobRes, n)}
	if buf == nil {
		b, err := mapMem(bytes)
		if err != nil {
			return nil, fmt.Errorf("map %d MiB: %w", bytes>>20, err)
		}
		buf, p.owned = b, true
	}
	p.buf = buf
	chunk := len(buf) / n &^ (512 - 1) // 4 KiB pages: workers never share a page
	if chunk < 2*line {
		chunk = len(buf) / n &^ (2*line - 1)
	}
	p.blk = min(blockWords, chunk) &^ (2*line - 1)
	if p.blk < 2*line {
		return nil, fmt.Errorf("buffer too small for %d threads", n)
	}
	allowed := allowedCPUs()
	p.cmds = make([]chan job, n)
	var touched sync.WaitGroup
	touched.Add(n)
	p.done.Add(n)
	for i := 0; i < n; i++ {
		p.cmds[i] = make(chan job)
		mine := buf[i*chunk : (i+1)*chunk]
		cpu := -1
		if len(cpus) > 0 {
			cpu = cpus[i%len(cpus)]
		}
		go p.worker(i, cpu, allowed, mine, &touched)
	}
	touched.Wait()
	return p, nil
}

func (p *pool) worker(id, cpu int, allowed []int, b []uint64, touched *sync.WaitGroup) {
	defer p.done.Done()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if cpu >= 0 && pinThread(cpu) {
		p.pinned.Add(1)
		defer unpinThread(allowed)
	}
	if p.owned {
		fill(b, uint64(id)+1) // first touch from the worker's own core: pages land on its NUMA node
	}
	touched.Done()
	var acc uint64
	i := 0
	for j := range p.cmds[id] {
		p.ready.Done()
		<-j.gate
		var bytes int64
		start := time.Now()
		for {
			n, s := doBlock(j.kernel, b, i, p.blk, uint64(i))
			acc += s
			bytes += n
			i++
			now := time.Now()
			if now.After(*j.deadline) || (j.stop != nil && j.stop.Load()) {
				break
			}
			if j.rate > 0 { // pace to the target rate
				due := start.Add(time.Duration(float64(bytes) / j.rate * 1e9))
				for wait := due.Sub(now); wait > 0; wait = due.Sub(time.Now()) {
					if j.stop != nil && j.stop.Load() || time.Now().After(*j.deadline) {
						break
					}
					if wait > 2*time.Millisecond {
						time.Sleep(wait - time.Millisecond)
					}
				}
			}
		}
		p.res <- jobRes{bytes, time.Now()}
	}
	sink.Add(acc)
}

// window runs kernel k on all workers for d and returns GB/s (total bytes over
// the time until the last worker stopped). rate paces each worker (0 = flat out).
func (p *pool) window(k int, d time.Duration, rate float64, stop *atomic.Bool) float64 {
	gate := make(chan struct{})
	p.ready.Add(p.n)
	dl := new(time.Time)
	j := job{kernel: k, gate: gate, rate: rate, stop: stop, deadline: dl}
	for _, c := range p.cmds {
		c <- j
	}
	p.ready.Wait()
	t0 := time.Now()
	*dl = t0.Add(d)
	if stop != nil {
		*dl = t0.Add(time.Hour)
	}
	close(gate)
	var total int64
	var last time.Time
	for i := 0; i < p.n; i++ {
		r := <-p.res
		total += r.bytes
		if r.end.After(last) {
			last = r.end
		}
	}
	el := last.Sub(t0).Seconds()
	if el <= 0 {
		return 0
	}
	return float64(total) / el / 1e9
}

func (p *pool) close() {
	for _, c := range p.cmds {
		close(c)
	}
	p.done.Wait()
	if p.owned {
		unmapMem(p.buf)
	}
}

type stepResult struct {
	Step
	rates [3][]float64
}

// ladderStep measures read, write and copy with n pinned threads on a fresh buffer.
func ladderStep(ctx context.Context, size int64, n int, order []int, win time.Duration, nwin int) (stepResult, bool, error) {
	runtime.GC()
	sr := stepResult{Step: Step{Threads: n}}
	p, err := newPool(n, order, size, nil)
	if err != nil {
		return sr, false, err
	}
	defer p.close()
	for k := kRead; k <= kCopy; k++ {
		p.window(k, win/3, 0, nil) // warm-up (not counted)
		for w := 0; w < nwin && ctx.Err() == nil; w++ {
			sr.rates[k] = append(sr.rates[k], p.window(k, win, 0, nil))
		}
	}
	sr.Read = round(best(sr.rates[kRead]), 2)
	sr.Write = round(best(sr.rates[kWrite]), 2)
	sr.Copy = round(best(sr.rates[kCopy]), 2)
	return sr, int(p.pinned.Load()) == n, nil
}

// onCPU runs f on a goroutine locked to an OS thread pinned to order[i] and waits.
func onCPU(order []int, i int, f func()) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		if i < len(order) && pinThread(order[i]) {
			defer unpinThread(allowedCPUs())
		}
		f()
	}()
	<-done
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

// fill writes every word (ordinary stores, like STREAM's fill without non-temporal hints).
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
