package membench

import (
	"context"
	"encoding/binary"
	"reflect"
	"testing"
	"time"
)

func TestBufferSize(t *testing.T) {
	cases := []struct {
		full bool
		free uint64
		want int64
	}{
		{false, 0, 512 << 20},
		{true, 0, 1 << 30},
		{true, 16 << 30, 1 << 30},
		{false, 1 << 30, 256 << 20},
		{true, 100 << 20, 64 << 20},
	}
	for _, c := range cases {
		if got := BufferSize(c.full, c.free); got != c.want {
			t.Errorf("BufferSize(%v, %d) = %d, want %d", c.full, c.free, got, c.want)
		}
	}
}

func TestLadder(t *testing.T) {
	for _, c := range []struct {
		n    int
		full bool
		want []int
	}{
		{1, true, []int{1}},
		{2, false, []int{1, 2}},
		{32, false, []int{1, 32}},
		{32, true, []int{1, 2, 4, 8, 16, 32}},
		{12, true, []int{1, 2, 4, 8, 12}},
		{2, true, []int{1, 2}},
	} {
		if got := Ladder(c.n, c.full); !reflect.DeepEqual(got, c.want) {
			t.Errorf("Ladder(%d,%v) = %v, want %v", c.n, c.full, got, c.want)
		}
	}
}

func TestKernels(t *testing.T) {
	b := make([]uint64, 1003)
	fill(b, 3)
	if s := sum(b); s != 3*1003 {
		t.Fatalf("sum = %d", s)
	}
	// copy kernel moves the first half into the second, counted twice
	c := make([]uint64, 64)
	for i := range c[:32] {
		c[i] = uint64(i)
	}
	n, _ := doBlock(kCopy, c, 0, 64, 0)
	if n != 64*8 || c[32+5] != 5 {
		t.Fatalf("copy moved %d bytes, c[37]=%d", n, c[37])
	}
}

func TestChaseVisitsEveryLine(t *testing.T) {
	b := make([]uint64, 64*line)
	_ = chase(context.Background(), b, time.Millisecond)
	seen := map[uint64]bool{}
	p := uint64(0)
	for i := 0; i < 64; i++ {
		if seen[p] {
			t.Fatalf("cycle shorter than 64 lines (%d)", i)
		}
		seen[p] = true
		p = b[p]
	}
	if p != 0 {
		t.Fatalf("not a single cycle")
	}
}

func TestCycleStartsSpread(t *testing.T) {
	b := make([]uint64, 1024*line)
	st := buildCycle(b)
	if len(st) != chains {
		t.Fatalf("starts %d", len(st))
	}
	// distance along the cycle between consecutive starts is 1024/16
	p := st[0]
	for i := 1; i <= 1024/chains; i++ {
		p = b[p]
	}
	if p != st[1] {
		t.Fatalf("start 1 is not 64 steps after start 0")
	}
}

func TestPctl(t *testing.T) {
	xs := []float64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}
	if pctl(xs, 50) != 5 || pctl(xs, 99) != 10 || pctl(xs, 0) != 1 {
		t.Fatal(pctl(xs, 50), pctl(xs, 99))
	}
}

func TestParseList(t *testing.T) {
	if got := parseList("0-3,8,10-11\n"); !reflect.DeepEqual(got, []int{0, 1, 2, 3, 8, 10, 11}) {
		t.Fatal(got)
	}
	if parseList("") != nil {
		t.Fatal("empty")
	}
}

// t17 builds a synthetic SMBIOS type 17 record.
func t17(sizeMB, width, mts int, typ byte, loc, bank string) []byte {
	s := make([]byte, 0x28)
	s[0], s[1] = 17, 0x28
	binary.LittleEndian.PutUint16(s[0x08:], uint16(width+8))
	binary.LittleEndian.PutUint16(s[0x0A:], uint16(width))
	binary.LittleEndian.PutUint16(s[0x0C:], uint16(sizeMB))
	s[0x10], s[0x11], s[0x12] = 1, 2, typ
	binary.LittleEndian.PutUint16(s[0x15:], uint16(mts))
	binary.LittleEndian.PutUint16(s[0x20:], uint16(mts))
	s = append(s, []byte(loc+"\x00"+bank+"\x00\x00")...)
	return s
}

func TestParseDMIAndTheory(t *testing.T) {
	var tbl []byte
	tbl = append(tbl, 0, 4, 0, 0, 'x', 0, 0) // a BIOS record with one string
	tbl = append(tbl, t17(0, 64, 2400, 0x1A, "DIMM 0", "P0 CHANNEL A")...)
	tbl = append(tbl, t17(16384, 64, 2400, 0x1A, "DIMM 1", "P0 CHANNEL A")...)
	tbl = append(tbl, t17(16384, 64, 2400, 0x1A, "DIMM 1", "P0 CHANNEL B")...)
	tbl = append(tbl, 127, 4, 0, 0, 0, 0)
	ds := parseDMI(tbl)
	if len(ds) != 2 || ds[0].SizeMB != 16384 || ds[0].Type != "DDR4" || ds[1].Bank != "P0 CHANNEL B" {
		t.Fatalf("%+v", ds)
	}
	th := theoryFrom(ds)
	if th == nil || th.Channels != 2 || th.MTs != 2400 || th.GBps != 38.4 {
		t.Fatalf("%+v", th)
	}
	// unknown speed (QEMU) → no theory
	if theoryFrom([]dimm{{SizeMB: 8192, Type: "DDR4", Loc: "DIMM 0"}}) != nil {
		t.Fatal("theory without speed/channel")
	}
}

func TestChannelKey(t *testing.T) {
	for in, want := range map[[2]string]string{
		{"DIMM 1", "P0 CHANNEL A"}:         "0/A",
		{"CPU1_DIMM_B2", "NODE 1"}:         "1/B",
		{"ChannelC-DIMM0", "BANK 2"}:       "0/C",
		{"P2-DIMMD1", "P1_Node1_Channel3"}: "1/3",
		{"DIMM 0", "Not Specified"}:        "",
		{"A1", "BANK 0"}:                   "",
		{"DIMM_A1", "CH A"}:                "0/A",
	} {
		if got := channelKey(dimm{Loc: in[0], Bank: in[1]}); got != want {
			t.Errorf("channelKey(%q,%q) = %q, want %q", in[0], in[1], got, want)
		}
	}
}

func TestSlowMask(t *testing.T) {
	xs := make([]float64, 100)
	for i := range xs {
		xs[i] = 300
	}
	xs[10], xs[20] = 5000, 1500 // 1500 < 2000 (10×300 raised to the floor) → not slow
	m, p50, _, mx := slowMask(xs, 0, 2000, 5000)
	if count(m) != 1 || !m[10] || p50 != 300 || mx != 5000 {
		t.Fatal(count(m), p50, mx)
	}
	// everything slow: the median cannot hide it behind the 5 ms ceiling
	for i := range xs {
		xs[i] = 20000
	}
	if m, _, _, _ := slowMask(xs, 0, 2000, 5000); count(m) != 100 {
		t.Fatal("slow everywhere", count(m))
	}
	// with an expected time (50 µs per MiB) the limit is max(500, 1000) µs
	xs[0], xs[1] = 50, 900
	if m, _, _, _ := slowMask(xs, 50, 1000, 5000); count(m) != 98 {
		t.Fatal("ref", count(m))
	}
}

func TestScoreOversell(t *testing.T) {
	ov := &Oversell{Balloon: &Balloon{Driver: "virtio_balloon", Features: []string{"stats", "free_page_reporting"}},
		MemTotal: 8128316 << 10, Claimed: 8 << 30, ClaimedSrc: "SMBIOS",
		Touch: &Touch{Blocks: 1000, ReGBps: 20}}
	scoreOversell(ov, "KVM", 30)
	if ov.Level != "none" || ov.Score != 0 {
		t.Fatalf("clean KVM: %s %d %+v", ov.Level, ov.Score, ov.Signals)
	}
	ov.Touch.ReSlow, ov.Touch.SlowBlocks, ov.Touch.ReP99 = 80, 80, 30000
	ov.Touch.ReHeavy, ov.Touch.HeavyBlocks = 60, 60
	scoreOversell(ov, "KVM", 30)
	if ov.Level != "strong" || ov.SlowPct != 8 {
		t.Fatalf("host swap: %s %v", ov.Level, ov.SlowPct)
	}
	// the same slowness while the guest itself swapped is not blamed on the host
	ov.Touch.GuestSwapMB = 500
	scoreOversell(ov, "KVM", 30)
	if ov.Level != "none" {
		t.Fatalf("guest swap: %s %+v", ov.Level, ov.Signals)
	}
	ov = &Oversell{Balloon: &Balloon{Driver: "virtio_balloon", InflatedBytes: 2 << 30}, MemTotal: 6 << 30, Claimed: 8 << 30, ClaimedSrc: "SMBIOS"}
	scoreOversell(ov, "KVM", 0)
	if ov.Level != "strong" {
		t.Fatalf("inflated: %s %+v", ov.Level, ov.Signals)
	}
	ov = &Oversell{Touch: &Touch{Blocks: 10}}
	scoreOversell(ov, "bare metal", 0)
	if ov.Level != "n/a" {
		t.Fatal(ov.Level)
	}
}

func TestRunSmall(t *testing.T) {
	if testing.Short() {
		t.Skip("allocates 64+ MiB")
	}
	r := Run(context.Background(), Options{FreeBytes: 256 << 20, Threads: 2, MaxPct: -1})
	if r.Error != "" || r.Read == nil || r.Read.Single <= 0 || r.Copy.Multi <= 0 || r.LatencyNS <= 0 || len(r.Levels) != 4 || len(r.Ladder) != 2 || r.LatDist == nil || len(r.Random) != 12 {
		t.Fatalf("bad result %+v", r)
	}
	t.Logf("ladder %+v · lat %v dist %+v · pinned %v · random %+v · numa %+v · oversell %+v", r.Ladder, r.Levels, r.LatDist, r.Pinned, r.Random, r.NUMA, r.Oversell)
}

func TestRunFullSmall(t *testing.T) {
	if testing.Short() {
		t.Skip("allocates 64+ MiB")
	}
	r := Run(context.Background(), Options{Full: true, FreeBytes: 256 << 20, Threads: 2, MaxPct: -1})
	if r.Error != "" || len(r.Loaded) != 5 || r.Loaded[0].LoadPct != 0 || r.Loaded[4].LoadPct != 100 || r.Loaded[4].LoadGBps <= 0 {
		t.Fatalf("bad loaded %+v %s", r.Loaded, r.Error)
	}
	t.Logf("loaded %+v", r.Loaded)
}

// screenTouch is the false positive from a real VPS (no oversell on the node):
// 3.8% of 2.5 GiB re-read at 1–2.3 ms per MiB, re-read 7.9 GB/s against an
// 11.3 GB/s read, first touch 1.0 GB/s (p50 857 µs, p99 2.2 ms), page sharing
// 1.02×, idle balloon with free page reporting, no steal.
func screenOversell(re []float64) *Oversell {
	ref := mib / (11.3 * 1e9) * 1e6
	rm, p50, p99, mx := slowMask(re, ref, 1000, 5000)
	hm := heavyMask(re, rm)
	tc := &Touch{Bytes: int64(len(re)) * mib, Blocks: len(re), ReBlocks: len(re), ReGBps: 7.9,
		FirstGBps: 1.0, FirstP50: 857, FirstP99: 2200, FirstMax: 4100, FirstSlow: 0,
		ReP50: p50, ReP99: p99, ReMax: mx, ReSlow: count(rm), ReHeavy: count(hm)}
	tc.SlowBlocks, tc.HeavyBlocks = tc.ReSlow, tc.ReHeavy
	return &Oversell{Balloon: &Balloon{Driver: "virtio_balloon", Features: []string{"stats", "free_page_reporting"}},
		Touch: tc, Share: &Share{Bytes: 128 * mib, PauseSec: 3, SameUS: 6, UniqUS: 6, Ratio: 1.02}}
}

// synthRe builds per-MiB re-read times: base µs everywhere, then n blocks spread
// evenly at the given µs (cycling through slow).
func synthRe(blocks int, base float64, n int, slow ...float64) []float64 {
	xs := make([]float64, blocks)
	for i := range xs {
		xs[i] = base + float64(i%7)
	}
	for k := 0; k < n; k++ {
		xs[k*blocks/n] = slow[k%len(slow)]
	}
	return xs
}

func TestScoreOversellScreen(t *testing.T) {
	// numbers straight from the report: score must be 0, level none
	ov := screenOversell(nil)
	ov.Touch = &Touch{Bytes: 2560 * mib, Blocks: 2560, ReBlocks: 2560, ReGBps: 7.9, FirstGBps: 1.0, FirstP50: 857, FirstP99: 2200,
		ReP99: 1100, ReMax: 2300, ReSlow: 97, SlowBlocks: 97}
	scoreOversell(ov, "KVM", 11.3)
	if ov.Level != "none" || ov.Score != 0 || ov.SlowPct != 0 {
		t.Fatalf("screen numbers: %s %d %.2f %+v", ov.Level, ov.Score, ov.SlowPct, ov.Signals)
	}
	// the same through the masks: 97 short pauses of 1.0–2.3 ms
	ov = screenOversell(synthRe(2560, 120, 97, 1050, 1400, 1800, 2300))
	scoreOversell(ov, "KVM", 11.3)
	if ov.Level != "none" || ov.Score != 0 || ov.Touch.ReSlow != 97 || ov.Touch.ReHeavy != 0 {
		t.Fatalf("screen masks: %s %d %+v %+v", ov.Level, ov.Score, ov.Signals, ov.Touch)
	}
	// CPU-busy host on the rig: 0.6% of MiB at 5–12 ms (vCPU preemption) stays a pause
	ov = screenOversell(synthRe(2496, 55, 15, 6000, 10200, 12100))
	scoreOversell(ov, "KVM", 15)
	if ov.Score != 0 {
		t.Fatalf("busy host: %d %+v", ov.Score, ov.Signals)
	}
	// host swap on NVMe (rig, MemoryMax 3020M): 78% over 1 ms, 16% over 5 ms, 0.35 GB/s
	ov = screenOversell(synthRe(2496, 55, 1947, 1100, 1300, 1500, 2500, 6000, 21000))
	ov.Touch.ReGBps = 0.35
	scoreOversell(ov, "KVM", 18.6)
	if ov.Level != "strong" || ov.SlowPct < 70 {
		t.Fatalf("host swap: %s %.1f %+v", ov.Level, ov.SlowPct, ov.Signals)
	}
	// fast swap: a third of MiB at 1.5–3 ms, none over 5 ms, re-read under half the read
	ov = screenOversell(synthRe(2496, 55, 830, 1500, 2200, 3000))
	ov.Touch.ReGBps = 1.2
	scoreOversell(ov, "KVM", 15)
	if ov.Level != "strong" {
		t.Fatalf("fast swap: %s %+v", ov.Level, ov.Signals)
	}
	// few heavy blocks (1.5% over 5 ms) on their own: some signs
	ov = screenOversell(synthRe(2496, 55, 38, 8000, 15000))
	ov.Touch.ReGBps = 15
	scoreOversell(ov, "KVM", 15)
	if ov.Level != "signs" {
		t.Fatalf("heavy 1.5%%: %s %+v", ov.Level, ov.Signals)
	}
}
