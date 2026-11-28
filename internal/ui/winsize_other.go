//go:build !linux && !darwin

package ui

import (
	"os"
	"strconv"
)

func termWidth() int { return TermWidth(os.Stderr) }

// TermWidth is $COLUMNS or 100 on this OS.
func TermWidth(*os.File) int {
	if c, err := strconv.Atoi(os.Getenv("COLUMNS")); err == nil && c > 20 {
		return c
	}
	return 100
}
