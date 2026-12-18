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
	if ov.Level != "none" || ov.Score != 1 {
		t.Fatalf("clean KVM: %s %d %+v", ov.Level, ov.Score, ov.Signals)
	}
	ov.Touch.ReSlow, ov.Touch.SlowBlocks, ov.Touch.ReP99 = 80, 80, 30000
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
