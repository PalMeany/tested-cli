//go:build darwin || dragonfly || freebsd || linux || netbsd || openbsd || solaris || zos

package ui

import (
	"os"
	"strconv"
	"strings"

	"github.com/muesli/termenv"
)

// DetectLight reports whether the terminal has a light background.
// Honors TESTED_THEME=light|dark, otherwise queries /dev/tty via OSC 11 (works even
// when stdin is /dev/null as in "curl ... | sh") and falls back to COLORFGBG.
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
	if f, err := os.OpenFile("/dev/tty", os.O_RDWR, 0); err == nil {
		defer f.Close()
		out := termenv.NewOutput(f, termenv.WithTTY(true))
		return !out.HasDarkBackground()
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
