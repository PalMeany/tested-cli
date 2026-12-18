package membench

import (
	"context"
	"fmt"
	"time"
)

// numaMatrix measures read bandwidth (all cores of the CPU node) and latency
// (one core) from every CPU node to memory bound on every memory node.
// With one node it only reports that; nil when the OS does not expose nodes.
func numaMatrix(ctx context.Context, allowed []int, full bool, prog func(string)) *NUMA {
	nodes := numaNodes(allowed)
	if len(nodes) == 0 {
		return nil
	}
	nu := &NUMA{Nodes: len(nodes)}
	if len(nodes) == 1 {
		return nu
	}
	var cpuN, memN []numaNode
	for _, n := range nodes {
		if len(n.CPUs) > 0 {
			cpuN = append(cpuN, n)
			nu.CPUNodes = append(nu.CPUNodes, n.ID)
		}
		if n.MemBytes > 0 {
			memN = append(memN, n)
			nu.MemNodes = append(nu.MemNodes, n.ID)
		}
	}
	if len(cpuN)*len(memN) > 64 {
		nu.Note = fmt.Sprintf("%d×%d nodes: matrix skipped", len(cpuN), len(memN))
		return nu
	}
	size := int64(128 << 20)
	win, lat := 150*time.Millisecond, 200*time.Millisecond
	if full {
		size, win, lat = 256<<20, 300*time.Millisecond, 500*time.Millisecond
	}
	nu.BW = make([][]float64, len(cpuN))
	nu.Lat = make([][]float64, len(cpuN))
	for i := range cpuN {
		nu.BW[i] = make([]float64, len(memN))
		nu.Lat[i] = make([]float64, len(memN))
	}
	placed := map[string]bool{}
	for j, mn := range memN {
		if ctx.Err() != nil {
			break
		}
		if mn.MemBytes < uint64(size)*4 {
			continue
		}
		buf, err := mapMem(size)
		if err != nil {
			continue
		}
		how := ""
		if bindNode(buf, mn.ID) {
			how = "mbind"
		} else if len(mn.CPUs) > 0 {
			how = "first-touch"
		}
		if how == "" {
			unmapMem(buf)
			continue
		}
		// fault the pages in from the memory node's own CPUs (or anywhere when bound)
		var starts []uint64
		toucher := cpuOrder(mn.CPUs)
		if len(toucher) == 0 {
			toucher = cpuOrder(allowed)
		}
		onCPU(toucher, 0, func() {
			fill(buf, 1)
			starts = buildCycle(buf[:min(len(buf), 64<<20/8)])
		})
		if nd := nodeOf(&buf[len(buf)/2]); nd >= 0 && nd != mn.ID {
			how += fmt.Sprintf(" (pages landed on node %d)", nd)
		}
		placed[how] = true
		for i, cn := range cpuN {
			if ctx.Err() != nil {
				break
			}
			prog(fmt.Sprintf("NUMA · CPU node %d → memory node %d", cn.ID, mn.ID))
			cores := physCores(cn.CPUs)
			if p, err := newPool(len(cores), cores, 0, buf); err == nil {
				p.window(kRead, win/3, 0, nil)
				nu.BW[i][j] = round(p.window(kRead, win, 0, nil), 1)
				p.close()
			}
			if starts != nil {
				onCPU(cores, 0, func() { nu.Lat[i][j] = round(walk(ctx, buf, starts[0], lat), 1) })
			}
		}
		unmapMem(buf)
	}
	for h := range placed {
		if nu.Placed != "" {
			nu.Placed += ", "
		}
		nu.Placed += h
	}
	return nu
}

// physCores keeps the first hardware thread of every core among cpus.
func physCores(cpus []int) []int {
	o := cpuOrder(cpus)
	seen := map[int]bool{}
	var out []int
	for _, c := range o {
		if k := coreKey(c); !seen[k] {
			seen[k] = true
			out = append(out, c)
		}
	}
	if len(out) == 0 {
		return cpus
	}
	return out
}
