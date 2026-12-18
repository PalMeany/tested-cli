//go:build linux

package membench

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/PalMeany/tested-cli/internal/cpubench"
)

// kv reads "key value [kB]" files (/proc/meminfo, /proc/vmstat, memory.stat).
func kv(p string) map[string]uint64 {
	out := map[string]uint64{}
	b, err := os.ReadFile(p)
	if err != nil {
		return out
	}
	for _, l := range strings.Split(string(b), "\n") {
		f := strings.Fields(l)
		if len(f) < 2 {
			continue
		}
		v, err := strconv.ParseUint(f[1], 10, 64)
		if err != nil {
			continue
		}
		if len(f) > 2 && f[2] == "kB" {
			v <<= 10
		}
		out[strings.TrimSuffix(f[0], ":")] = v
	}
	return out
}

func memAvailable() uint64 { return kv("/proc/meminfo")["MemAvailable"] }

// cgroupHeadroom is how much more this process may allocate under its memory
// cgroup limits (v2 memory.max/high, v1 limit_in_bytes), counting inactive page
// cache as reclaimable. ok=false when no limit applies.
func cgroupHeadroom() (uint64, bool) {
	best, found := ^uint64(0), false
	consider := func(lim, cur, inactive uint64) {
		if lim == 0 || lim >= 1<<60 {
			return
		}
		used := cur
		if inactive < used {
			used -= inactive
		}
		h := uint64(0)
		if lim > used {
			h = lim - used
		}
		if h < best {
			best = h
		}
		found = true
	}
	num := func(p string) uint64 {
		s := readStr(p)
		if s == "" || s == "max" {
			return 0
		}
		v, _ := strconv.ParseUint(s, 10, 64)
		return v
	}
	for _, l := range strings.Split(readStr("/proc/self/cgroup"), "\n") {
		parts := strings.SplitN(l, ":", 3)
		if len(parts) != 3 {
			continue
		}
		v2 := parts[0] == "0" && parts[1] == ""
		v1 := false
		for _, c := range strings.Split(parts[1], ",") {
			if c == "memory" {
				v1 = true
			}
		}
		if !v1 && !v2 {
			continue
		}
		root := "/sys/fs/cgroup"
		if v1 {
			root = "/sys/fs/cgroup/memory"
		}
		dir := filepath.Join(root, parts[2])
		if _, err := os.Stat(dir); err != nil {
			dir = root // cgroup namespace: our cgroup is the root of the mount
		}
		for {
			if v2 {
				lim := num(dir + "/memory.max")
				if h := num(dir + "/memory.high"); h > 0 && (lim == 0 || h < lim) {
					lim = h
				}
				consider(lim, num(dir+"/memory.current"), kv(dir + "/memory.stat")["inactive_file"])
			} else {
				consider(num(dir+"/memory.limit_in_bytes"), num(dir+"/memory.usage_in_bytes"), kv(dir + "/memory.stat")["total_inactive_file"])
			}
			if dir == root || len(dir) <= len(root) {
				break
			}
			dir = filepath.Dir(dir)
		}
	}
	return best, found
}

var balloonFeatures = []string{"must_tell_host", "stats", "deflate_on_oom", "free_page_hint", "page_poison", "free_page_reporting"}

func balloonInfo() *Balloon {
	var b *Balloon
	devs, _ := filepath.Glob("/sys/bus/virtio/devices/virtio*")
	for _, d := range devs {
		if readStr(d+"/device") != "0x0005" {
			continue
		}
		b = &Balloon{Driver: "virtio-balloon (no driver bound)"}
		if l, err := os.Readlink(d + "/driver"); err == nil {
			b.Driver = filepath.Base(l)
		}
		feat := readStr(d + "/features")
		for i, name := range balloonFeatures {
			if i < len(feat) && feat[i] == '1' {
				b.Features = append(b.Features, name)
			}
		}
		vm := kv("/proc/vmstat")
		if in, de := vm["balloon_inflate"], vm["balloon_deflate"]; in > de {
			b.InflatedBytes = int64(in-de) * int64(os.Getpagesize())
		}
		return b
	}
	switch {
	case exists("/sys/bus/vmbus/drivers/hv_balloon"):
		return &Balloon{Driver: "hv_balloon (Hyper-V dynamic memory)"}
	case exists("/sys/module/vmw_balloon"):
		return &Balloon{Driver: "vmw_balloon"}
	case exists("/sys/devices/system/xen_memory/xen_memory0/target_kb"):
		b = &Balloon{Driver: "xen balloon"}
		if t, err := strconv.ParseUint(readStr("/sys/devices/system/xen_memory/xen_memory0/target_kb"), 10, 64); err == nil {
			b.Features = append(b.Features, fmt.Sprintf("target %s", gib(t<<10)))
		}
	}
	return b
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

// claimedRAM is the installed RAM: SMBIOS DIMM sizes (root) or present memory blocks.
func claimedRAM() (uint64, string) {
	if t := dmiTotal(); t > 0 {
		return t, "SMBIOS"
	}
	bs, err := strconv.ParseUint(readStr("/sys/devices/system/memory/block_size_bytes"), 16, 64)
	if err != nil || bs == 0 {
		return 0, ""
	}
	blocks, _ := filepath.Glob("/sys/devices/system/memory/memory[0-9]*")
	if len(blocks) == 0 {
		return 0, ""
	}
	return bs * uint64(len(blocks)), "memory blocks"
}

func setOOMAdj(v string) string {
	old := readStr("/proc/self/oom_score_adj")
	_ = os.WriteFile("/proc/self/oom_score_adj", []byte(v), 0)
	return old
}

func collectOversell(ctx context.Context, ov *Oversell, o Options, readRef float64, prog func(string)) {
	mi := kv("/proc/meminfo")
	ov.MemTotal, ov.SwapTotal = mi["MemTotal"], mi["SwapTotal"]
	if ov.SwapTotal > mi["SwapFree"] {
		ov.SwapUsed = ov.SwapTotal - mi["SwapFree"]
	}
	ov.Claimed, ov.ClaimedSrc = claimedRAM()
	if c, err := strconv.ParseUint(readStr("/sys/kernel/kexec_crash_size"), 10, 64); err == nil {
		ov.Crash = c
	}
	ov.Balloon = balloonInfo()
	if o.RAMTotal == 0 {
		o.RAMTotal = ov.MemTotal
	}
	plan := touchPlan(o)
	plan.readRef = readRef
	if plan.pct <= 0 {
		ov.Note = "touch test skipped (--mem-max-pct 0)"
		return
	}
	cpuA := cpubench.ReadTimes()
	ov.Touch, ov.Share = touchTest(ctx, plan, prog)
	if u := cpubench.Delta(cpuA, cpubench.ReadTimes()); u.OK {
		ov.StealPct = round(u.Steal, 1)
	}
	if ov.Touch == nil && ov.Note == "" {
		ov.Note = "touch test skipped: too little free RAM"
	}
}

// touchTest faults in up to plan.pct of available RAM in 64 MiB mappings,
// checking MemAvailable / cgroup headroom / guest swap before every chunk, then
// reads it all back. Everything is unmapped before it returns.
func touchTest(ctx context.Context, plan touchOpts, prog func(string)) (*Touch, *Share) {
	avail, limit := memAvailable(), "MemAvailable"
	if h, ok := cgroupHeadroom(); ok && h < avail {
		avail, limit = h, "cgroup limit"
	}
	if avail < plan.reserve+512*mib {
		return nil, nil
	}
	target := int64(min(avail*uint64(plan.pct)/100, avail-plan.reserve))
	if target < 256*mib {
		return nil, nil
	}
	old := setOOMAdj("1000") // if anything goes wrong the OOM killer takes us, not the services
	defer setOOMAdj(old)

	t := &Touch{Avail: avail, Limit: limit, TargetPct: plan.pct}
	var maps [][]uint64
	defer func() {
		for _, m := range maps {
			unmapMem(m)
		}
	}()
	vm0 := kv("/proc/vmstat")
	start := time.Now()

	// page-sharing regions first, so the touch test doubles as their pause
	var sh *Share
	var same, uniq []uint64
	if int64(2*plan.share) < target/4 {
		var e1, e2 error
		same, e1 = mapMem(plan.share)
		uniq, e2 = mapMem(plan.share)
		if e1 == nil && e2 == nil {
			maps = append(maps, same, uniq)
			fillPages(same, false)
			fillPages(uniq, true)
			sh = &Share{Bytes: plan.share}
			t.Bytes += 2 * plan.share
		} else {
			unmapMem(same)
			unmapMem(uniq)
			same, uniq = nil, nil
		}
	}
	shareFilled := time.Now()

	const chunk = 64 * mib
	var first []float64
	var chunks [][]uint64
	floor := plan.reserve + chunk
	for t.Bytes+chunk <= target {
		if ctx.Err() != nil {
			t.Stopped = "cancelled"
			break
		}
		if time.Since(start) > plan.budget {
			t.Stopped = fmt.Sprintf("time cap %s", plan.budget)
			break
		}
		a := memAvailable()
		if h, ok := cgroupHeadroom(); ok && h < a {
			a = h
		}
		if a < floor {
			t.Stopped = "free RAM reached the safety floor"
			break
		}
		if vm := kv("/proc/vmstat"); vm["pswpout"]-vm0["pswpout"] > 4096 {
			t.Stopped = "the guest started swapping"
			break
		}
		c, err := mapMem(chunk)
		if err != nil {
			t.Stopped = "mmap: " + err.Error()
			break
		}
		maps = append(maps, c)
		chunks = append(chunks, c)
		if len(chunks)%16 == 1 {
			prog(fmt.Sprintf("oversell · touching RAM %s / %s", sizeLabel(t.Bytes), sizeLabel(target)))
		}
		for lo := 0; lo+mib/8 <= len(c); lo += mib / 8 {
			first = append(first, touchBlock(c[lo:lo+mib/8], uint64(len(first))<<20))
		}
		t.Bytes += chunk
	}
	if len(chunks) == 0 {
		return nil, nil
	}
	prog("oversell · re-reading touched RAM")
	var re []float64
	reStart := time.Now()
reread:
	for _, c := range chunks {
		for lo := 0; lo+mib/8 <= len(c); lo += mib / 8 {
			if ctx.Err() != nil {
				break reread
			}
			if time.Since(reStart) > plan.budget {
				t.Stopped = strings.TrimPrefix(t.Stopped+"; re-read stopped at the time cap", "; ")
				break reread
			}
			re = append(re, readBlock(c[lo:lo+mib/8]))
		}
	}
	if sh != nil && ctx.Err() == nil {
		if w := plan.pause - time.Since(shareFilled); w > 0 {
			prog("oversell · page-sharing pause")
			select {
			case <-ctx.Done():
			case <-time.After(w):
			}
		}
		sh.PauseSec = round(time.Since(shareFilled).Seconds(), 1)
		sh.SameUS = round(rewritePages(same, 7), 1)
		sh.UniqUS = round(rewritePages(uniq, 7), 1)
		if sh.UniqUS > 0 {
			sh.Ratio = round(sh.SameUS/sh.UniqUS, 2)
		}
	}
	vm1 := kv("/proc/vmstat")
	t.Seconds = round(time.Since(start).Seconds(), 2)
	t.Blocks = len(first)
	t.ReBlocks = len(re)
	t.PctOfAvail = round(float64(t.Bytes)/float64(avail)*100, 1)
	if d := vm1["pswpout"] - vm0["pswpout"]; d > 0 {
		t.GuestSwapMB = round(float64(d)*float64(os.Getpagesize())/mib, 1)
	}
	t.GuestReclaim = vm1["pgscan_direct"] > vm0["pgscan_direct"]

	if p := os.Getenv("TESTED_OVERSELL_DUMP"); p != "" {
		dumpBlocks(p, first, re)
	}
	fm, fp50, fp99, fmax := slowMask(first, 0, 2000, 5000)
	t.FirstP50, t.FirstP99, t.FirstMax = round(fp50, 1), round(fp99, 1), round(fmax, 1)
	t.FirstSlow = count(fm)
	var ft float64
	for _, x := range first {
		ft += x
	}
	if ft > 0 {
		t.FirstGBps = round(float64(len(first))*mib/(ft/1e6)/1e9, 2)
	}
	ref := 0.0
	if plan.readRef > 0 {
		ref = mib / (plan.readRef * 1e9) * 1e6 // expected µs per MiB at the measured read bandwidth
	}
	rm, rp50, rp99, rmax := slowMask(re, ref, 1000, 5000)
	t.ReP50, t.ReP99, t.ReMax = round(rp50, 1), round(rp99, 1), round(rmax, 1)
	t.ReSlow = count(rm)
	hm := heavyMask(re, rm)
	t.ReHeavy = count(hm)
	var rt float64
	for _, x := range re {
		rt += x
	}
	if rt > 0 {
		t.ReGBps = round(float64(len(re))*mib/(rt/1e6)/1e9, 2)
	}
	for i := range fm {
		if fm[i] || (i < len(rm) && rm[i]) {
			t.SlowBlocks++
		}
		if fm[i] || (i < len(hm) && hm[i]) {
			t.HeavyBlocks++
		}
	}
	return t, sh
}

// dumpBlocks writes the per-MiB µs of both passes (debug: TESTED_OVERSELL_DUMP=file).
func dumpBlocks(p string, first, re []float64) {
	var b strings.Builder
	for i, x := range first {
		r := -1.0
		if i < len(re) {
			r = re[i]
		}
		fmt.Fprintf(&b, "%d %.1f %.1f\n", i, x, r)
	}
	_ = os.WriteFile(p, []byte(b.String()), 0o644)
}
