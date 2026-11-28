//go:build linux || darwin

package ui

import (
	"os"
	"strconv"
	"syscall"
	"unsafe"
)

func fdWidth(f *os.File) int {
	var ws struct{ Row, Col, X, Y uint16 }
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), uintptr(syscall.TIOCGWINSZ), uintptr(unsafe.Pointer(&ws))); e == 0 && ws.Col > 20 {
		return int(ws.Col)
	}
	return 0
}

func termWidth() int { return TermWidth(os.Stderr) }

// TermWidth is the column count of f, then $COLUMNS, then 100.
func TermWidth(f *os.File) int {
	if c := fdWidth(f); c > 0 {
		return c
	}
	if c, err := strconv.Atoi(os.Getenv("COLUMNS")); err == nil && c > 20 {
		return c
	}
	return 100
}
