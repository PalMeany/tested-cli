// Package disk measures storage honestly: O_DIRECT (or a durable fallback), 4K random and 1M sequential.
package disk

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/PalMeany/tested-cli/internal/cleanup"
	"github.com/PalMeany/tested-cli/internal/stats"
)

const (
	align = 4096
	mib   = 1 << 20

	// QDRand is the deep queue for 4K random I/O, QDSeq the queue for 1M sequential I/O.
	QDRand = 16
	QDSeq  = 8

	EngineURing = "io_uring"
	EngineSync  = "sync-threads"
)

// Phase is one access pattern.
type Phase struct {
	Name    string  `json:"name"`
	Block   int     `json:"block_bytes"`
	Workers int     `json:"workers"`
	QD      int     `json:"qd,omitempty"`
	Engine  string  `json:"engine,omitempty"` // io_uring | sync-threads
	Seconds float64 `json:"seconds"`
	Ops     int64   `json:"ops"`
	IOPS    float64 `json:"iops"`
	MBps    float64 `json:"mb_s"`
	LatP50  float64 `json:"lat_p50_us"`
	LatP95  float64 `json:"lat_p95_us"`
	LatP99  float64 `json:"lat_p99_us"`
	LatMax  float64 `json:"lat_max_us"`
	Error   string  `json:"error,omitempty"`
}

// Result is the Disk section.
type Result struct {
	Dir        string    `json:"dir"`
	FS         string    `json:"fs,omitempty"`
	Mode       string    `json:"cache_bypass"` // O_DIRECT | F_NOCACHE | O_DSYNC+fadvise | none
	Direct     bool      `json:"direct"`
	Engine     string    `json:"engine,omitempty"` // io_uring | sync-threads
	QD         int       `json:"qd,omitempty"`     // queue depth of the 4K random phases
	FileBytes  int64     `json:"file_bytes"`
	FreeBytes  uint64    `json:"free_bytes,omitempty"`
	SeqWrite   *Phase    `json:"seq_write_1m,omitempty"`
	SeqRead    *Phase    `json:"seq_read_1m,omitempty"`
	RandRead1  *Phase    `json:"rand_read_4k_qd1,omitempty"`
	RandWrite1 *Phase    `json:"rand_write_4k_qd1,omitempty"`
	RandRead   *Phase    `json:"rand_read_4k_qd16,omitempty"`
	RandWrite  *Phase    `json:"rand_write_4k_qd16,omitempty"`
	WriteCurve []float64 `json:"seq_write_curve_mb_s,omitempty"` // per second
	BurstMBps  float64   `json:"burst_mb_s,omitempty"`
	SustMBps   float64   `json:"sustained_mb_s,omitempty"`
	Warnings   []string  `json:"warnings,omitempty"`
	Error      string    `json:"error,omitempty"`
}

// Options controls sizes and durations.
type Options struct {
	Dir         string
	TargetBytes int64         // desired test file size (will be clamped by free space)
	AdaptiveRAM uint64        // full profile: size file to exceed RAM cache (0 = off)
	WriteCap    time.Duration // max time for the sequential write / file creation
	PhaseDur    time.Duration // per random/seq-read phase
	Curve       bool
	Progress    func(string)
}

// ChooseSize picks a file size: target, or ~1.25×RAM when adaptive, never more than
// 40% of free space and always leaving at least 1 GiB free. Minimum 64 MiB.
func ChooseSize(target int64, ram, free uint64) (int64, string) {
	size := target
	note := ""
	if ram > 0 {
		want := int64(float64(ram) * 1.25)
		if want < 1<<30 {
			want = 1 << 30
		}
		if want > 8<<30 {
			want = 8 << 30
		}
		if want > size {
			size = want
		}
	}
	if free > 0 {
		lim := int64(float64(free) * 0.4)
		if keep := int64(free) - (1 << 30); keep < lim {
			lim = keep
		}
		if size > lim {
			size = lim
			note = fmt.Sprintf("file limited to %d MiB by free space", size/mib)
		}
	}
	size = size / mib * mib
	if size < 64*mib {
		return 0, "not enough free space for a disk test (need ≥ 64 MiB + 1 GiB reserve)"
	}
	return size, note
}

// PickDir returns a writable directory that is not tmpfs (RAM) when possible.
func PickDir(pref string) (string, string) {
	cands := []string{}
	if pref != "" {
		return pref, fsType(pref)
	}
	if wd, err := os.Getwd(); err == nil {
		cands = append(cands, wd)
	}
	if h, err := os.UserHomeDir(); err == nil {
		cands = append(cands, h)
	}
	cands = append(cands, "/var/tmp", "/root", os.TempDir())
	for _, d := range cands {
		t := fsType(d)
		if isRAMfs(t) || !writable(d) {
			continue
		}
		return d, t
	}
	d := os.TempDir()
	return d, fsType(d)
}

func isRAMfs(t string) bool { return t == "tmpfs" || t == "ramfs" }

func writable(d string) bool {
	f, err := os.CreateTemp(d, ".tested-probe-")
	if err != nil {
		return false
	}
	n := f.Name()
	f.Close()
	os.Remove(n)
	return true
}

// alignedBuf returns a 4096-aligned slice of n bytes filled with incompressible data.
func alignedBuf(n int, seed uint64) []byte {
	raw := make([]byte, n+align)
	off := align - int(uintptr(unsafe.Pointer(&raw[0]))&(align-1))
	if off == align {
		off = 0
	}
	b := raw[off : off+n]
	r := rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))
	for i := 0; i+8 <= len(b); i += 8 {
		v := r.Uint64()
		for j := 0; j < 8; j++ {
			b[i+j] = byte(v >> (8 * j))
		}
	}
	return b
}

// Run executes the disk suite. The test file is always removed.
func Run(ctx context.Context, o Options) *Result {
	p := o.Progress
	if p == nil {
		p = func(string) {}
	}
	dir, fs := PickDir(o.Dir)
	res := &Result{Dir: dir, FS: fs}
	if isRAMfs(fs) {
		res.Warnings = append(res.Warnings, "test dir is on "+fs+" (RAM) — results do not reflect the disk")
	}
	res.FreeBytes = freeBytes(dir)
	size, note := ChooseSize(o.TargetBytes, o.AdaptiveRAM, res.FreeBytes)
	if note != "" && size == 0 {
		res.Error = note
		return res
	}
	if note != "" {
		res.Warnings = append(res.Warnings, note)
	}
	path := filepath.Join(dir, fmt.Sprintf(".tested-%d.bin", os.Getpid()))
	cleanup.Register(path)
	defer cleanup.Remove(path)

	f, mode, err := openTest(path)
	if err != nil {
		res.Error = "open test file: " + err.Error()
		return res
	}
	res.Mode = mode
	res.Direct = mode == "O_DIRECT" || mode == "F_NOCACHE"

	res.Engine, res.QD = EngineSync, QDRand
	if os.Getenv("TESTED_DISK_ENGINE") != "sync" {
		if err := probeRing(f); err == nil {
			res.Engine = EngineURing
		} else if !errors.Is(err, errNoRingPlatform) {
			res.Warnings = append(res.Warnings, "io_uring unavailable ("+err.Error()+") — sync threads, IOPS may be CPU-bound")
		}
	}
	ring := res.Engine == EngineURing

	// 1. sequential write = file creation
	p(fmt.Sprintf("seq write 1M QD%d → %d MiB", QDSeq, size/mib))
	sw, written, curve := seqWrite(ctx, f, size, o.WriteCap, o.Curve, p, ring)
	f.Close()
	res.SeqWrite = sw
	res.FileBytes = written
	if o.Curve && len(curve) > 0 {
		res.WriteCurve = curve
		res.BurstMBps, res.SustMBps = burstSustained(curve)
	}
	if written < 16*mib {
		if sw.Error == "" {
			sw.Error = "too little data written"
		}
		res.Error = "seq write failed: " + sw.Error
		return res
	}
	dropCache(path)
	f, _, err = openTest(path)
	if err != nil {
		res.Error = "reopen: " + err.Error()
		return res
	}
	defer f.Close()

	phases := []struct {
		dst         **Phase
		label, name string
		bs, qd      int
		write, seq  bool
	}{
		{&res.SeqRead, "seq read 1M", "seq_read_1m", mib, QDSeq, false, true},
		{&res.RandRead1, "4K random read", "rand_read_4k_qd1", 4096, 1, false, false},
		{&res.RandRead, "4K random read", "rand_read_4k_qd16", 4096, QDRand, false, false},
		{&res.RandWrite1, "4K random write", "rand_write_4k_qd1", 4096, 1, true, false},
		{&res.RandWrite, "4K random write", "rand_write_4k_qd16", 4096, QDRand, true, false},
	}
	for _, ph := range phases {
		if ctx.Err() != nil {
			break
		}
		p(fmt.Sprintf("%s QD%d", ph.label, ph.qd))
		*ph.dst = runPhase(ctx, f, ph.name, ph.bs, ph.qd, written, o.PhaseDur, ph.write, ph.seq, ring)
		if e := (*ph.dst).Engine; ph.qd > 1 && e != res.Engine && res.Engine == EngineURing {
			res.Warnings = append(res.Warnings, ph.name+" fell back to sync threads")
		}
	}
	return res
}

func burstSustained(curve []float64) (float64, float64) {
	if len(curve) == 0 {
		return 0, 0
	}
	n := 3
	if len(curve) < n {
		n = len(curve)
	}
	burst := stats.Mean(curve[:n])
	tail := curve[len(curve)/2:]
	return stats.Round(burst, 1), stats.Round(stats.Mean(tail), 1)
}

// seqWrite creates the test file with 1M sequential writes, QDSeq in flight.
func seqWrite(ctx context.Context, f *os.File, size int64, capDur time.Duration, curve bool, p func(string), ring bool) (*Phase, int64, []float64) {
	ph := &Phase{Name: "seq_write_1m", Block: mib, QD: QDSeq}
	t0 := time.Now()
	var mu sync.Mutex
	var pts []float64
	var done, lastDone int64
	lastT := t0
	// tick runs after every completed block (any goroutine): progress + per-second curve.
	tick := func() {
		mu.Lock()
		defer mu.Unlock()
		done += mib
		if now := time.Now(); now.Sub(lastT) >= time.Second {
			mbps := float64(done-lastDone) / 1e6 / now.Sub(lastT).Seconds()
			if curve {
				pts = append(pts, stats.Round(mbps, 1))
			}
			p(fmt.Sprintf("seq write 1M  %d/%d MiB  %.0f MB/s", done/mib, size/mib, mbps))
			lastT, lastDone = now, done
		}
	}
	var issued atomic.Int64
	next := func() (int64, bool) {
		off := issued.Add(mib) - mib
		return off, off+mib <= size
	}
	stop := func() bool { return ctx.Err() != nil || (capDur > 0 && time.Since(t0) > capDur) }
	lats, ops, err := ioRun(ph, ring, stop, f, mib, QDSeq, true, next, tick)
	if err != nil {
		ph.Error = err.Error()
	}
	if err := f.Sync(); err != nil && ph.Error == "" {
		ph.Error = "fsync: " + err.Error()
	}
	el := time.Since(t0)
	written := ops * mib
	fill(ph, lats, ops, el, mib)
	return ph, written, pts
}

func fill(ph *Phase, lats []float64, ops int64, el time.Duration, bs int) {
	ph.Ops = ops
	ph.Seconds = stats.Round(el.Seconds(), 2)
	if el > 0 {
		ph.IOPS = stats.Round(float64(ops)/el.Seconds(), 0)
		ph.MBps = stats.Round(float64(ops)*float64(bs)/1e6/el.Seconds(), 1)
	}
	sort.Float64s(lats)
	ph.LatP50 = stats.Round(stats.PercentileSorted(lats, 50), 0)
	ph.LatP95 = stats.Round(stats.PercentileSorted(lats, 95), 0)
	ph.LatP99 = stats.Round(stats.PercentileSorted(lats, 99), 0)
	if len(lats) > 0 {
		ph.LatMax = lats[len(lats)-1]
	}
}

// runPhase keeps qd bs-sized reads/writes in flight for d. Sequential phases walk the file in order.
func runPhase(ctx context.Context, f *os.File, name string, bs, qd int, fileSize int64, d time.Duration, write, seq, ring bool) *Phase {
	ph := &Phase{Name: name, Block: bs, QD: qd}
	blocks := fileSize / int64(bs)
	if blocks < 1 {
		ph.Error = "file too small"
		return ph
	}
	var mu sync.Mutex
	r := rand.New(rand.NewPCG(uint64(qd)+99, 12345))
	var cur int64
	next := func() (int64, bool) {
		mu.Lock()
		defer mu.Unlock()
		var blk int64
		if seq {
			blk = cur % blocks
			cur++
		} else {
			blk = r.Int64N(blocks)
		}
		return blk * int64(bs), true
	}
	t0 := time.Now()
	stop := func() bool { return ctx.Err() != nil || time.Since(t0) >= d }
	lats, ops, err := ioRun(ph, ring, stop, f, bs, qd, write, next, nil)
	el := time.Since(t0)
	if write {
		f.Sync()
	}
	fill(ph, lats, ops, el, bs)
	if err != nil {
		ph.Error = err.Error()
	}
	return ph
}

// ioRun runs the I/O loop on io_uring when allowed (falling back if the ring cannot be
// created) or on qd goroutines doing synchronous pread/pwrite, and records the engine.
func ioRun(ph *Phase, ring bool, stop func() bool, f *os.File, bs, qd int, write bool, next func() (int64, bool), onDone func()) ([]float64, int64, error) {
	// QD1 stays a plain blocking pread/pwrite: one request has nothing to queue, and the
	// syscall path is the lowest-latency (and fio "psync") way to measure it.
	if ring && qd > 1 {
		lats, ops, err := ringIO(stop, f, bs, qd, write, next, onDone)
		var se errRingSetup
		if !errors.As(err, &se) {
			ph.Engine, ph.Workers = EngineURing, 1
			return lats, ops, err
		}
	}
	ph.Engine, ph.Workers = EngineSync, qd
	return syncIO(stop, f, bs, qd, write, next, onDone)
}

// syncIO: qd goroutines, each with one blocking pread/pwrite in flight.
func syncIO(stop func() bool, f *os.File, bs, qd int, write bool, next func() (int64, bool), onDone func()) ([]float64, int64, error) {
	var halt atomic.Bool
	var ops atomic.Int64
	var mu sync.Mutex
	var firstErr error
	all := make([][]float64, qd)
	var wg sync.WaitGroup
	for w := 0; w < qd; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			buf := alignedBuf(bs, uint64(w)+7)
			lats := make([]float64, 0, 4096)
			for !halt.Load() {
				if stop() {
					halt.Store(true)
					break
				}
				off, ok := next()
				if !ok {
					halt.Store(true)
					break
				}
				s := time.Now()
				var err error
				if write {
					_, err = f.WriteAt(buf, off)
				} else {
					_, err = f.ReadAt(buf, off)
				}
				if err != nil {
					mu.Lock()
					if firstErr == nil {
						firstErr = err
					}
					mu.Unlock()
					halt.Store(true)
					break
				}
				lats = append(lats, float64(time.Since(s).Nanoseconds())/1000)
				ops.Add(1)
				if onDone != nil {
					onDone()
				}
			}
			all[w] = lats
		}(w)
	}
	wg.Wait()
	var lats []float64
	for _, l := range all {
		lats = append(lats, l...)
	}
	return lats, ops.Load(), firstErr
}

var errNoDirect = errors.New("direct I/O unsupported")

var errNoRingPlatform = errors.New("io_uring is Linux-only")

// errRingSetup marks failures to create or use a ring (seccomp, io_uring_disabled, old kernel).
type errRingSetup struct{ err error }

func (e errRingSetup) Error() string { return e.err.Error() }
func (e errRingSetup) Unwrap() error { return e.err }
