package membench

import (
	"context"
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

func TestKernels(t *testing.T) {
	b := make([]uint64, 1003)
	fill(b, 3)
	if s := sum(b); s != 3*1003 {
		t.Fatalf("sum = %d", s)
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

func TestRunSmall(t *testing.T) {
	if testing.Short() {
		t.Skip("allocates 64 MiB")
	}
	r := Run(context.Background(), Options{FreeBytes: 256 << 20, Threads: 2})
	if r.Error != "" || r.Read == nil || r.Read.Single <= 0 || r.Copy.Multi <= 0 || r.LatencyNS <= 0 || len(r.Levels) != 4 {
		t.Fatalf("bad result %+v", r)
	}
	t.Logf("read %.1f/%.1f write %.1f/%.1f copy %.1f/%.1f GB/s · lat %v", r.Read.Single, r.Read.Multi, r.Write.Single, r.Write.Multi, r.Copy.Single, r.Copy.Multi, r.Levels)
}
