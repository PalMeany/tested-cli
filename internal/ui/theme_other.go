//go:build !(darwin || dragonfly || freebsd || linux || netbsd || openbsd || solaris || zos)

package ui

import (
	"os"
	"strconv"
	"strings"
)

// DetectLight reports whether the terminal has a light background.
func DetectLight(tty bool) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("TESTED_THEME"))) {
	case "light":
		return true
	case "dark":
		return false
	}
	if !tty {
		return false
	}
	return lightFromColorFGBG(os.Getenv("COLORFGBG"))
}

func lightFromColorFGBG(v string) bool {
	if !strings.Contains(v, ";") {
		return false
	}
	parts := strings.Split(v, ";")
	bg, err := strconv.Atoi(strings.TrimSpace(parts[len(parts)-1]))
	if err != nil {
		return false
	}
	return bg == 7 || (bg >= 9 && bg <= 15)
}
