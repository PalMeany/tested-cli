//go:build linux

package membench

import (
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"unsafe"
)

const canPin = true

// cpuMask is a sched_setaffinity / mbind bitmask for up to 1024 CPUs / nodes.
type cpuMask [16]uint64

func (m *cpuMask) set(i int) {
	if i >= 0 && i < len(m)*64 {
		m[i/64] |= 1 << (i % 64)
	}
}

// allowedCPUs is the affinity mask of this process (honours taskset / cpusets).
func allowedCPUs() []int {
	var m cpuMask
	_, _, e := syscall.RawSyscall(syscall.SYS_SCHED_GETAFFINITY, 0, unsafe.Sizeof(m), uintptr(unsafe.Pointer(&m)))
	if e != 0 {
		return nil
	}
	var out []int
	for i := 0; i < len(m)*64; i++ {
		if m[i/64]&(1<<(i%64)) != 0 {
			out = append(out, i)
		}
	}
	return out
}

// pinThread binds the calling OS thread (the goroutine must be locked) to cpus.
func pinThread(cpus ...int) bool {
	if len(cpus) == 0 {
		return false
	}
	var m cpuMask
	for _, c := range cpus {
		m.set(c)
	}
	// pid 0 = the calling thread
	_, _, e := syscall.RawSyscall(syscall.SYS_SCHED_SETAFFINITY, 0, unsafe.Sizeof(m), uintptr(unsafe.Pointer(&m)))
	return e == 0
}

// unpinThread restores the process-wide affinity on the calling thread.
func unpinThread(allowed []int) { pinThread(allowed...) }

// cpuOrder sorts allowed CPUs so that one hardware thread of every physical
// core comes first (spread over packages), SMT siblings after: 4 workers on a
// 16-core / 32-thread box land on 4 different cores, not on 2 cores × 2 threads.
func cpuOrder(allowed []int) []int {
	type key struct{ pkg, core int }
	rank := map[key]int{} // how many siblings of this core are already placed
	type cpuT struct{ cpu, pkg, core, sib int }
	var cs []cpuT
	for _, c := range allowed {
		base := "/sys/devices/system/cpu/cpu" + strconv.Itoa(c) + "/topology/"
		pkg := readInt(base+"physical_package_id", 0)
		core := readInt(base+"core_id", c)
		k := key{pkg, core}
		cs = append(cs, cpuT{c, pkg, core, rank[k]})
		rank[k]++
	}
	// round-robin over packages inside each sibling rank
	var out []int
	for s := 0; ; s++ {
		var byPkg = map[int][]int{}
		var pkgs []int
		for _, c := range cs {
			if c.sib == s {
				if _, ok := byPkg[c.pkg]; !ok {
					pkgs = append(pkgs, c.pkg)
				}
				byPkg[c.pkg] = append(byPkg[c.pkg], c.cpu)
			}
		}
		if len(pkgs) == 0 {
			break
		}
		sort.Ints(pkgs)
		for i := 0; ; i++ {
			added := false
			for _, p := range pkgs {
				if i < len(byPkg[p]) {
					out = append(out, byPkg[p][i])
					added = true
				}
			}
			if !added {
				break
			}
		}
	}
	if len(out) != len(allowed) {
		return allowed
	}
	return out
}

type numaNode struct {
	ID       int
	CPUs     []int // allowed CPUs of the node
	MemBytes uint64
}

// numaNodes lists NUMA nodes from /sys/devices/system/node.
func numaNodes(allowed []int) []numaNode {
	ok := map[int]bool{}
	for _, c := range allowed {
		ok[c] = true
	}
	dirs, _ := filepath.Glob("/sys/devices/system/node/node[0-9]*")
	var out []numaNode
	for _, d := range dirs {
		id, err := strconv.Atoi(strings.TrimPrefix(filepath.Base(d), "node"))
		if err != nil {
			continue
		}
		n := numaNode{ID: id}
		for _, c := range parseList(readStr(d + "/cpulist")) {
			if ok[c] {
				n.CPUs = append(n.CPUs, c)
			}
		}
		if b, err := os.ReadFile(d + "/meminfo"); err == nil {
			for _, l := range strings.Split(string(b), "\n") {
				f := strings.Fields(l)
				if len(f) >= 4 && f[2] == "MemTotal:" {
					kb, _ := strconv.ParseUint(f[3], 10, 64)
					n.MemBytes = kb << 10
				}
			}
		}
		out = append(out, n)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

const (
	mpolBind    = 2
	mpolFNode   = 1 << 0
	mpolFAddr   = 1 << 1
	maxNodeBits = 1024
)

// bindNode asks the kernel to place the pages of b (not yet touched) on node.
func bindNode(b []uint64, node int) bool {
	if len(b) == 0 {
		return false
	}
	var m cpuMask
	m.set(node)
	_, _, e := syscall.Syscall6(syscall.SYS_MBIND, uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)*8), mpolBind,
		uintptr(unsafe.Pointer(&m)), maxNodeBits, 0)
	return e == 0
}

// nodeOf returns the NUMA node holding the page at p (-1 if unknown).
func nodeOf(p *uint64) int {
	var node int32 = -1
	_, _, e := syscall.Syscall6(syscall.SYS_GET_MEMPOLICY, uintptr(unsafe.Pointer(&node)), 0, 0,
		uintptr(unsafe.Pointer(p)), mpolFNode|mpolFAddr, 0)
	if e != 0 {
		return -1
	}
	return int(node)
}

// mapMem returns anonymous memory outside the Go heap (the GC never scans or moves it).
func mapMem(bytes int64) ([]uint64, error) {
	b, err := syscall.Mmap(-1, 0, int(bytes), syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_ANON|syscall.MAP_PRIVATE)
	if err != nil {
		return nil, err
	}
	return unsafe.Slice((*uint64)(unsafe.Pointer(&b[0])), len(b)/8), nil
}

func unmapMem(b []uint64) {
	if len(b) == 0 {
		return
	}
	_ = syscall.Munmap(unsafe.Slice((*byte)(unsafe.Pointer(&b[0])), len(b)*8))
}

// coreKey identifies the physical core of cpu (package and core id).
func coreKey(cpu int) int {
	base := "/sys/devices/system/cpu/cpu" + strconv.Itoa(cpu) + "/topology/"
	return readInt(base+"physical_package_id", 0)<<20 | readInt(base+"core_id", cpu)
}
