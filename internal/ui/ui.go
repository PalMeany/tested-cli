// Package ui renders colors, boxes, bars and the live status line.
//
// Three output modes:
//   - fancy + color: rounded boxes, gradients, truecolor (downsampled to 256/16 colors when needed);
//   - fancy, no color (NO_COLOR, --color=never on a TTY): same layout, zero ANSI escapes;
//   - plain (--plain, stdout is not a TTY): simple aligned tables, no escapes, pipe/markdown friendly.
package ui

import (
	"io"
	"os"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

// Color enables ANSI styling. Fancy enables the boxed layout.
var (
	Color = true
	Fancy = false
)

var rend = newRenderer(io.Discard, termenv.TrueColor)

func newRenderer(w io.Writer, p termenv.Profile) *lipgloss.Renderer {
	r := lipgloss.NewRenderer(w)
	r.SetColorProfile(p)
	r.SetHasDarkBackground(true)
	return r
}

// Options decide the output mode.
type Options struct {
	ColorMode string // auto | always | never
	Plain     bool
	TTY       bool // the human-readable output is a terminal
	Env       func(string) string
}

// Resolved is the decision taken by Setup.
type Resolved struct {
	Color   bool
	Fancy   bool
	Profile termenv.Profile
}

// Decide computes the mode without touching globals (unit-testable).
func Decide(o Options) Resolved {
	env := o.Env
	if env == nil {
		env = os.Getenv
	}
	mode := strings.ToLower(o.ColorMode)
	if mode == "" {
		mode = "auto"
	}
	dumb := env("TERM") == "dumb"
	res := Resolved{Profile: termenv.Ascii}
	switch {
	case mode == "always":
		res.Color, res.Fancy = true, !o.Plain
		res.Profile = termenv.TrueColor
		if env("TESTED_COLOR_PROFILE") == "256" {
			res.Profile = termenv.ANSI256
		}
		return res
	case o.Plain || !o.TTY || dumb:
		return res
	}
	res.Fancy = true
	if mode == "never" || env("NO_COLOR") != "" {
		return res
	}
	res.Color = true
	ct := strings.ToLower(env("COLORTERM"))
	term := env("TERM")
	switch {
	case ct == "truecolor" || ct == "24bit" || strings.Contains(term, "direct") ||
		env("TERM_PROGRAM") == "iTerm.app" || env("TERM_PROGRAM") == "WezTerm" || env("TERM_PROGRAM") == "ghostty" ||
		strings.Contains(term, "kitty") || strings.Contains(term, "ghostty") || env("WT_SESSION") != "":
		res.Profile = termenv.TrueColor
	case strings.Contains(term, "256"):
		res.Profile = termenv.ANSI256
	default:
		res.Profile = termenv.ANSI256 // practically every terminal in use today
	}
	return res
}

// Setup applies a decision globally.
func Setup(r Resolved) {
	Color, Fancy = r.Color, r.Fancy
	p := r.Profile
	if !r.Color {
		p = termenv.Ascii
	}
	rend = newRenderer(io.Discard, p)
}

// Style returns a new style bound to the active renderer.
func Style() lipgloss.Style { return rend.NewStyle() }

// palette
var (
	// warm palette of tested.netkitty.dev
	CText   = lipgloss.Color("#EFE9DF") // --fg
	CCream  = lipgloss.Color("#F6F2EA") // --cream
	CKey    = lipgloss.Color("#9A9186") // --mut
	CDim    = lipgloss.Color("#6D655C") // --dim
	CBorder = lipgloss.Color("#524940") // --line, lifted for contrast on dark terminals
	CGood   = lipgloss.Color("#9FCF8F") // --ok
	CWarn   = lipgloss.Color("#E3B35F") // --warn
	CBad    = lipgloss.Color("#E2786A") // --bad
	CAccent = lipgloss.Color("#E8C48A") // --acc
	CCyan   = lipgloss.Color("#D9B68C") // links / highlights (warm, softer than the accent)
	CInk    = lipgloss.Color("#141210") // --bg: text on colored pills
)

func fg(c lipgloss.Color, s string) string {
	if !Color {
		return s
	}
	return rend.NewStyle().Foreground(c).Render(s)
}

func Bold(s string) string {
	if !Color {
		return s
	}
	return rend.NewStyle().Bold(true).Render(s)
}

// Dim is muted gray text.
func Dim(s string) string    { return fg(CDim, s) }
func Key(s string) string    { return fg(CKey, s) }
func Text(s string) string   { return fg(CText, s) }
func Green(s string) string  { return fg(CGood, s) }
func Yellow(s string) string { return fg(CWarn, s) }
func Red(s string) string    { return fg(CBad, s) }
func Cyan(s string) string   { return fg(CCyan, s) }
func Accent(s string) string { return fg(CAccent, s) }

// Value is bold bright text (values next to muted keys).
func Value(s string) string {
	if !Color {
		return s
	}
	return rend.NewStyle().Bold(true).Foreground(CText).Render(s)
}

// GradeHex is the color of a letter grade.
func GradeHex(g string) lipgloss.Color {
	switch {
	case strings.HasPrefix(g, "A"):
		return CGood
	case g == "B":
		return lipgloss.Color("#C4D680")
	case g == "C":
		return CWarn
	case g == "D":
		return lipgloss.Color("#E39660")
	case g == "F":
		return CBad
	}
	return CDim
}

// GradeColor colors a letter grade.
func GradeColor(g string) string {
	if !Color {
		return g
	}
	return rend.NewStyle().Bold(true).Foreground(GradeHex(g)).Render(g)
}

// GradeBadge renders a grade as a colored pill: " A " on a tinted background.
func GradeBadge(g string) string {
	if !Color {
		return "[" + g + "]"
	}
	return rend.NewStyle().Bold(true).Foreground(CInk).Background(GradeHex(g)).Render(" " + g + " ")
}

// IsTTY reports whether f is a character device.
func IsTTY(f *os.File) bool {
	st, err := f.Stat()
	if err != nil {
		return false
	}
	return st.Mode()&os.ModeCharDevice != 0
}

// VisibleLen is the printable cell width of s ignoring ANSI escapes.
func VisibleLen(s string) int { return ansi.StringWidth(s) }

// Truncate cuts s to w visible cells (with an ellipsis), keeping escapes balanced.
func Truncate(s string, w int) string {
	if w <= 0 || VisibleLen(s) <= w {
		return s
	}
	out := ansi.Truncate(s, w, "…")
	if Color && strings.Contains(out, "\x1b[") {
		out += "\x1b[0m"
	}
	return out
}

// Pad right-pads s to w visible columns.
func Pad(s string, w int) string {
	if d := w - VisibleLen(s); d > 0 {
		return s + strings.Repeat(" ", d)
	}
	return s
}

// PadLeft left-pads s to w visible columns.
func PadLeft(s string, w int) string {
	if d := w - VisibleLen(s); d > 0 {
		return strings.Repeat(" ", d) + s
	}
	return s
}

// Strip removes ANSI escapes.
func Strip(s string) string { return ansi.Strip(s) }

// Width clamps a terminal width to the layout range: never wider than MaxWidth so
// reports stay readable on wide monitors, and at most the terminal on narrow ones.
const (
	MaxWidth = 96
	MinWidth = 40
)

func Width(term int) int {
	if term <= 0 {
		term = 100
	}
	if term > MaxWidth {
		return MaxWidth
	}
	if term < MinWidth {
		return MinWidth
	}
	return term
}
