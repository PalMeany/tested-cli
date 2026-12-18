//go:build linux

package membench

import (
	"context"
	"testing"
	"time"
)

func TestTouchSmall(t *testing.T) {
	if testing.Short() {
		t.Skip("touches RAM")
	}
	if memAvailable() < 2<<30 {
		t.Skip("needs 2 GiB free")
	}
	plan := touchOpts{pct: 3, budget: 2 * time.Second, share: 8 * mib, pause: 0, reserve: 512 * mib}
	tc, sh := touchTest(context.Background(), plan, func(string) {})
	if tc == nil || tc.Blocks == 0 || tc.FirstGBps <= 0 || tc.ReGBps <= 0 {
		t.Fatalf("%+v", tc)
	}
	t.Logf("touch %+v share %+v", tc, sh)
}

func TestKV(t *testing.T) {
	m := kv("/proc/meminfo")
	if m["MemTotal"] == 0 {
		t.Fatal("MemTotal")
	}
	h, ok := cgroupHeadroom()
	t.Logf("cgroup headroom %d %v · balloon %+v", h, ok, balloonInfo())
}
