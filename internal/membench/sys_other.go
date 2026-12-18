//go:build !linux

package membench

import "runtime"

const canPin = false

func allowedCPUs() []int {
	out := make([]int, runtime.NumCPU())
	for i := range out {
		out[i] = i
	}
	return out
}

func pinThread(cpus ...int) bool   { return false }
func unpinThread(allowed []int)    {}
func cpuOrder(allowed []int) []int { return allowed }

type numaNode struct {
	ID       int
	CPUs     []int
	MemBytes uint64
}

func numaNodes(allowed []int) []numaNode { return nil }
func bindNode(b []uint64, node int) bool { return false }
func nodeOf(p *uint64) int               { return -1 }

// mapMem falls back to the Go heap ([]uint64 is never scanned by the GC).
func mapMem(bytes int64) ([]uint64, error) { return make([]uint64, bytes/8), nil }
func unmapMem(b []uint64)                  {}

func coreKey(cpu int) int { return cpu }
