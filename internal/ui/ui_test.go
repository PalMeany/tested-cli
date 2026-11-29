package ui

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/muesli/termenv"
)

func env(kv map[string]string) func(string) string { return func(k string) string { return kv[k] } }

func TestDecide(t *testing.T) {
	cases := []struct {
		name         string
		o            Options
		color, fancy bool
		prof         termenv.Profile
	}{
		{"pipe", Options{TTY: false, Env: env(nil)}, false, false, termenv.Ascii},
		{"plain flag", Options{TTY: true, Plain: true, Env: env(nil)}, false, false, termenv.Ascii},
		{"no_color tty", Options{TTY: true, Env: env(map[string]string{"NO_COLOR": "1"})}, false, true, termenv.Ascii},
		{"never", Options{TTY: true, ColorMode: "never", Env: env(nil)}, false, true, termenv.Ascii},
		{"dumb", Options{TTY: true, Env: env(map[string]string{"TERM": "dumb"})}, false, false, termenv.Ascii},
		{"truecolor", Options{TTY: true, Env: env(map[string]string{"COLORTERM": "truecolor"})}, true, true, termenv.TrueColor},
		{"256", Options{TTY: true, Env: env(map[string]string{"TERM": "xterm-256color"})}, true, true, termenv.ANSI256},
		{"always pipe", Options{TTY: false, ColorMode: "always", Env: env(map[string]string{"NO_COLOR": "1"})}, true, true, termenv.TrueColor},
		{"always plain", Options{TTY: false, ColorMode: "always", Plain: true, Env: env(nil)}, true, false, termenv.TrueColor},
	}
	for _, c := range cases {
		r := Decide(c.o)
		if r.Color != c.color || r.Fancy != c.fancy || r.Profile != c.prof {
			t.Errorf("%s: got %+v", c.name, r)
		}
	}
}

func TestTruncatePad(t *testing.T) {
	Setup(Resolved{Color: true, Fancy: true, Profile: termenv.TrueColor})
	defer Setup(Resolved{})
	s := Green("hello") + " world"
	if VisibleLen(s) != 11 {
		t.Fatal(VisibleLen(s))
	}
	tr := Truncate(s, 6)
	if VisibleLen(tr) != 6 || !strings.HasSuffix(tr, "\x1b[0m") {
		t.Fatalf("%q", tr)
	}
	if VisibleLen(Pad(s, 15)) != 15 || VisibleLen(PadLeft("ab", 5)) != 5 {
		t.Fatal("pad")
	}
}

func TestWidgetsPlainAndColor(t *testing.T) {
	Setup(Resolved{})
	if b := Bar(0.5, 10); b != "▰▰▰▰▰▱▱▱▱▱" {
		t.Fatalf("plain bar %q", b)
	}
	if s := Spark([]float64{1, 2, 3, 4, 5, 6, 7, 8}, 0, false); s != "▁▂▃▄▅▆▇█" {
		t.Fatalf("spark %q", s)
	}
	if Gradient("abc", gCream, gAmber) != "abc" || GradeBadge("A") != "[A]" {
		t.Fatal("no-color widgets must be plain")
	}
	Setup(Resolved{Color: true, Fancy: true, Profile: termenv.TrueColor})
	defer Setup(Resolved{})
	b := Bar(1, 10)
	if !strings.Contains(b, "38;2;") || Strip(b) != "▰▰▰▰▰▰▰▰▰▰" {
		t.Fatalf("truecolor bar %q", b)
	}
	// first cell red, last green
	if !strings.Contains(b, "38;2;226;120;10") || !strings.Contains(b, "38;2;159;207;14") {
		t.Fatalf("bar ramp %q", b)
	}
	if g := Brand("tested-cli"); strings.Count(g, "38;2;") != 10 || Strip(g) != "tested-cli" {
		t.Fatalf("brand %q", g)
	}
	Setup(Resolved{Color: true, Fancy: true, Profile: termenv.ANSI256})
	if b := Bar(0.5, 4); strings.Contains(b, "38;2;") || !strings.Contains(b, "38;5;240") || strings.Contains(b, "38;5;232") {
		t.Fatalf("256 bar empty cell should be 240, not black 232: %q", b)
	}
	if v := Value("AMD Ryzen"); !strings.Contains(v, "\x1b[1m") || strings.Contains(v, "38;5;") || strings.Contains(v, "38;2;") {
		t.Fatalf("value should use bold terminal default foreground (no hardcoded fg): %q", v)
	}
	if tx := Text("hello"); tx != "hello" {
		t.Fatalf("text should use terminal default foreground: %q", tx)
	}
	if br := Brand("tested-cli"); strings.Contains(br, "38;5;224") || strings.Contains(br, "38;5;223") || !strings.Contains(br, "38;5;222") {
		t.Fatalf("256 brand should avoid pink 223/224: %q", br)
	}
}

func TestLightTheme(t *testing.T) {
	// Decide honors Light, TESTED_THEME, and explicit --theme override.
	if r := Decide(Options{TTY: true, Light: true, Env: env(nil)}); !r.Light {
		t.Fatalf("expected auto light: %+v", r)
	}
	if r := Decide(Options{TTY: true, Light: false, Env: env(map[string]string{"TESTED_THEME": "light"})}); !r.Light {
		t.Fatalf("expected env light: %+v", r)
	}
	if r := Decide(Options{TTY: true, Light: true, Theme: "dark", Env: env(map[string]string{"TESTED_THEME": "light"})}); r.Light {
		t.Fatalf("expected flag dark to override env/auto: %+v", r)
	}
	if r := Decide(Options{TTY: true, Light: false, Theme: "light", Env: env(map[string]string{"TESTED_THEME": "dark"})}); !r.Light {
		t.Fatalf("expected flag light to override env: %+v", r)
	}

	// COLORFGBG parser
	if !lightFromColorFGBG("0;15") || !lightFromColorFGBG("0;7") || lightFromColorFGBG("15;0") || lightFromColorFGBG("") {
		t.Fatal("lightFromColorFGBG mismatch")
	}

	// Light palette uses dark high-contrast stops, not dark-theme cream.
	Setup(Resolved{Color: true, Fancy: true, Light: true, Profile: termenv.TrueColor})
	defer Setup(Resolved{})
	if br := Brand("tested-cli"); strings.Contains(br, "246;242;234") || !strings.Contains(br, "58;43;29") {
		t.Fatalf("light brand should start dark espresso, not cream: %q", br)
	}
	if string(GradeHex("A")) != "#2D7A3E" {
		t.Fatalf("light grade A hex: %q", GradeHex("A"))
	}
	if b := Bar(0.5, 4); !strings.Contains(b, "38;2;200;192;182") {
		t.Fatalf("light bar empty cell mismatch: %q", b)
	}
	Setup(Resolved{Color: true, Fancy: true, Light: true, Profile: termenv.ANSI256})
	if br := Brand("tested-cli"); strings.Contains(br, "38;5;255") || !strings.Contains(br, "38;5;236") {
		t.Fatalf("light 256 brand should not use white 255: %q", br)
	}
}

func TestBox(t *testing.T) {
	for _, color := range []bool{false, true} {
		Setup(Resolved{Color: color, Fancy: true, Profile: termenv.TrueColor})
		for _, w := range []int{40, 80, 96} {
			box := Box(Bold("Title")+" · something long enough to be cut at narrow widths", GradeBadge("A+"),
				[]string{"short", strings.Repeat("x", 200), Green("✓") + " ok"}, w)
			lines := strings.Split(strings.TrimRight(box, "\n"), "\n")
			if len(lines) != 5 {
				t.Fatalf("lines %d", len(lines))
			}
			for _, l := range lines {
				if VisibleLen(l) != w {
					t.Errorf("color=%v w=%d: line width %d: %q", color, w, VisibleLen(l), Strip(l))
				}
			}
			if !strings.HasPrefix(Strip(lines[0]), "╭─") || !strings.HasPrefix(Strip(lines[4]), "╰") {
				t.Errorf("rounded border missing: %q", Strip(lines[0]))
			}
			if !color && strings.Contains(box, "\x1b") {
				t.Error("escape in no-color box")
			}
		}
	}
	Setup(Resolved{})
}

func TestBigGrade(t *testing.T) {
	Setup(Resolved{})
	for _, g := range []string{"A+", "A", "B", "C", "D", "F", "?"} {
		rows := BigGrade(g)
		if len(rows) != 5 || strings.TrimSpace(strings.Join(rows, "")) == "" {
			t.Fatalf("%s: %q", g, rows)
		}
	}
}

func TestLivePlain(t *testing.T) {
	var b bytes.Buffer
	l := NewLive(&b, false, false)
	l.Phase("cpu", "single")
	l.Tick("ignored")
	l.Done()
	if b.String() != "[cpu] single\n" {
		t.Fatalf("%q", b.String())
	}
}

func TestLiveLine(t *testing.T) {
	Setup(Resolved{})
	l := &Live{tty: true, start: time.Now().Add(-75 * time.Second), done: map[string]bool{}}
	l.Steps("system", "cpu", "disk", "net", "ip")
	l.Phase("system", "x")
	l.Phase("cpu", "4K random")
	l.secStart = time.Now().Add(-5 * time.Second)
	line := l.Line(3, 120)
	for _, want := range []string{"CPU", "4K random", "00:05", "01:15", "✓system", "●cpu", "○disk"} {
		if !strings.Contains(line, want) {
			t.Errorf("line lacks %q: %q", want, line)
		}
	}
	if n := VisibleLen(l.Line(3, 30)); n > 30 {
		t.Errorf("narrow line %d cols", n)
	}
}
