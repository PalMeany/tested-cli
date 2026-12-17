//go:build linux

package disk

// A minimal io_uring driver on raw syscalls: one ring, qd requests in flight,
// IORING_OP_READ/WRITE (kernel ≥ 5.6). No SQPOLL, no registered buffers — just enough
// to keep a real queue depth without one thread per request.

import (
	"errors"
	"fmt"
	"os"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

const (
	sysIoUringSetup = 425 // same number on amd64, arm64 and every other arch since 5.1
	sysIoUringEnter = 426

	opRead  = 22
	opWrite = 23

	offSQRing = 0
	offCQRing = 0x8000000
	offSQEs   = 0x10000000

	enterGetEvents = 1
)

type sqOffsets struct {
	head, tail, ringMask, ringEntries, flags, dropped, array, resv1 uint32
	userAddr                                                        uint64
}

type cqOffsets struct {
	head, tail, ringMask, ringEntries, overflow, cqes, flags, resv1 uint32
	userAddr                                                        uint64
}

type uringParams struct {
	sqEntries, cqEntries, flags, sqThreadCPU, sqThreadIdle, features, wqFd uint32
	resv                                                                   [3]uint32
	sqOff                                                                  sqOffsets
	cqOff                                                                  cqOffsets
}

type uringSQE struct {
	opcode, flags uint8
	ioprio        uint16
	fd            int32
	off, addr     uint64
	len, rwFlags  uint32
	userData      uint64
	bufIndex      uint16
	personality   uint16
	spliceFdIn    int32
	addr3, pad    uint64
}

type uringCQE struct {
	userData uint64
	res      int32
	flags    uint32
}

type ring struct {
	fd                   int
	sqMem, cqMem, sqeMem []byte
	sqTail, sqMask       *uint32
	sqArray              []uint32
	sqes                 []uringSQE
	cqHead, cqTail       *uint32
	cqMask               *uint32
	cqes                 []uringCQE
	pending              uint32
}

func newRing(entries uint32) (*ring, error) {
	var p uringParams
	fd, _, e := syscall.Syscall(sysIoUringSetup, uintptr(entries), uintptr(unsafe.Pointer(&p)), 0)
	if e != 0 {
		return nil, errRingSetup{e}
	}
	r := &ring{fd: int(fd)}
	fail := func(err error) (*ring, error) {
		r.close()
		return nil, errRingSetup{err}
	}
	prot, flags := syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_SHARED|syscall.MAP_POPULATE
	var err error
	if r.sqMem, err = syscall.Mmap(r.fd, offSQRing, int(p.sqOff.array+p.sqEntries*4), prot, flags); err != nil {
		return fail(err)
	}
	if r.cqMem, err = syscall.Mmap(r.fd, offCQRing, int(p.cqOff.cqes+p.cqEntries*uint32(unsafe.Sizeof(uringCQE{}))), prot, flags); err != nil {
		return fail(err)
	}
	if r.sqeMem, err = syscall.Mmap(r.fd, offSQEs, int(p.sqEntries)*int(unsafe.Sizeof(uringSQE{})), prot, flags); err != nil {
		return fail(err)
	}
	u32 := func(m []byte, off uint32) *uint32 { return (*uint32)(unsafe.Pointer(&m[off])) }
	r.sqTail, r.sqMask = u32(r.sqMem, p.sqOff.tail), u32(r.sqMem, p.sqOff.ringMask)
	r.sqArray = unsafe.Slice(u32(r.sqMem, p.sqOff.array), p.sqEntries)
	r.sqes = unsafe.Slice((*uringSQE)(unsafe.Pointer(&r.sqeMem[0])), p.sqEntries)
	r.cqHead, r.cqTail, r.cqMask = u32(r.cqMem, p.cqOff.head), u32(r.cqMem, p.cqOff.tail), u32(r.cqMem, p.cqOff.ringMask)
	r.cqes = unsafe.Slice((*uringCQE)(unsafe.Pointer(&r.cqMem[p.cqOff.cqes])), p.cqEntries)
	return r, nil
}

func (r *ring) close() {
	for _, m := range [][]byte{r.sqeMem, r.cqMem, r.sqMem} {
		if m != nil {
			syscall.Munmap(m)
		}
	}
	syscall.Close(r.fd)
}

// push queues one read/write; the caller guarantees free SQ space (≤ entries in flight).
func (r *ring) push(op uint8, fd int, buf []byte, off int64, ud uint64) {
	tail := atomic.LoadUint32(r.sqTail)
	idx := tail & *r.sqMask
	r.sqes[idx] = uringSQE{opcode: op, fd: int32(fd), off: uint64(off),
		addr: uint64(uintptr(unsafe.Pointer(&buf[0]))), len: uint32(len(buf)), userData: ud}
	r.sqArray[idx] = idx
	atomic.StoreUint32(r.sqTail, tail+1)
	r.pending++
}

// enter submits pending SQEs and waits for at least minComplete completions.
func (r *ring) enter(minComplete uint32) error {
	for {
		n, _, e := syscall.Syscall6(sysIoUringEnter, uintptr(r.fd), uintptr(r.pending), uintptr(minComplete), enterGetEvents, 0, 0)
		if e == syscall.EINTR || e == syscall.EAGAIN {
			if e == syscall.EAGAIN {
				time.Sleep(50 * time.Microsecond)
			}
			continue
		}
		if e != 0 {
			return e
		}
		if uint32(n) >= r.pending {
			r.pending = 0
		} else {
			r.pending -= uint32(n)
		}
		return nil
	}
}

func (r *ring) reap(fn func(ud uint64, res int32)) {
	head := atomic.LoadUint32(r.cqHead)
	tail := atomic.LoadUint32(r.cqTail)
	for ; head != tail; head++ {
		c := r.cqes[head&*r.cqMask]
		fn(c.userData, c.res)
	}
	atomic.StoreUint32(r.cqHead, head)
}

// ringIO keeps qd bs-sized ops in flight on f until next() runs dry, the deadline passes
// or ctx is done, then drains. Latencies are submit→completion in µs. onDone runs after
// every successful op on the calling goroutine.
func ringIO(stop func() bool, f *os.File, bs, qd int, write bool, next func() (int64, bool), onDone func()) ([]float64, int64, error) {
	r, err := newRing(uint32(qd))
	if err != nil {
		return nil, 0, err
	}
	defer r.close()
	fd := int(f.Fd())
	op := uint8(opRead)
	if write {
		op = opWrite
	}
	bufs := make([][]byte, qd)
	starts := make([]time.Time, qd)
	lats := make([]float64, 0, 1<<16)
	var ops int64
	var firstErr error
	inflight, stopped := 0, false
	issue := func(slot int) {
		if stopped || stop() {
			stopped = true
			return
		}
		off, ok := next()
		if !ok {
			stopped = true
			return
		}
		starts[slot] = time.Now()
		r.push(op, fd, bufs[slot], off, uint64(slot))
		inflight++
	}
	for i := range bufs {
		bufs[i] = alignedBuf(bs, uint64(i)+7)
		issue(i)
	}
	for inflight > 0 {
		if err := r.enter(1); err != nil {
			// requests may still be in flight: keep the buffers alive past ring teardown
			leak = append(leak, bufs...)
			return lats, ops, fmt.Errorf("io_uring_enter: %w", err)
		}
		r.reap(func(ud uint64, res int32) {
			slot := int(ud)
			inflight--
			if res < 0 || int(res) != bs {
				if firstErr == nil {
					if res < 0 {
						firstErr = syscall.Errno(-res)
					} else {
						firstErr = fmt.Errorf("short io: %d of %d bytes", res, bs)
					}
				}
				stopped = true
				return
			}
			lats = append(lats, float64(time.Since(starts[slot]).Nanoseconds())/1000)
			ops++
			if onDone != nil {
				onDone()
			}
			issue(slot)
		})
	}
	return lats, ops, firstErr
}

var leak [][]byte

// probeRing checks that io_uring works on this file: ring setup and one 4K read.
func probeRing(f *os.File) error {
	r, err := newRing(2)
	if err != nil {
		return err
	}
	defer r.close()
	buf := alignedBuf(align, 5)
	r.push(opRead, int(f.Fd()), buf, 0, 1)
	if err := r.enter(1); err != nil {
		leak = append(leak, buf)
		return errRingSetup{err}
	}
	var res int32 = 1 << 30
	r.reap(func(_ uint64, v int32) { res = v })
	if res == 1<<30 {
		return errRingSetup{errors.New("no completion")}
	}
	if res < 0 {
		return errRingSetup{syscall.Errno(-res)}
	}
	return nil
}
