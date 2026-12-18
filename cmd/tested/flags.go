package main

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

type options struct {
	profile  string // quick, full, long
	duration time.Duration
	only     map[string]bool
	jsonOut  string // "" = off, "-" = stdout
	mdOut    string
	plain    bool
	color    string // auto, always, never
	theme    string // auto, dark, light
	render   string // re-render a saved JSON report
	version  bool
	help     bool
	dir      string
	dpi      string // auto, on, off
	hideIP   bool
	verbose  bool // full grade breakdown in the verdict
	memPct   int  // --mem-max-pct: touch-test cap in % of available RAM (0 = profile default, -1 = skip)
}

var sections = []string{"cpu", "mem", "disk", "net", "ip"}

func parseArgs(args []string) (*options, error) {
	o := &options{profile: "quick", dpi: "auto", color: "auto", theme: "auto", hideIP: true, only: map[string]bool{}}
	profileSet := ""
	setProfile := func(p string) error {
		if profileSet != "" && profileSet != p {
			return fmt.Errorf("--%s and --%s are mutually exclusive", profileSet, p)
		}
		profileSet, o.profile = p, p
		return nil
	}
	durSet := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		name, val, hasVal := strings.Cut(a, "=")
		if !strings.HasPrefix(name, "-") {
			return nil, fmt.Errorf("unexpected argument %q (see --help)", a)
		}
		name = strings.TrimLeft(name, "-")
		// value for flags that require one
		need := func() (string, error) {
			if hasVal {
				return val, nil
			}
			if i+1 < len(args) {
				i++
				return args[i], nil
			}
			return "", fmt.Errorf("--%s needs a value", name)
		}
		// optional value: next arg if it is "-" or does not look like a flag
		opt := func() string {
			if hasVal {
				return val
			}
			if i+1 < len(args) && (args[i+1] == "-" || !strings.HasPrefix(args[i+1], "-")) {
				i++
				return args[i]
			}
			return "-"
		}
		switch name {
		case "quick", "q":
			if err := setProfile("quick"); err != nil {
				return nil, err
			}
		case "full", "f":
			if err := setProfile("full"); err != nil {
				return nil, err
			}
		case "long", "l":
			if err := setProfile("long"); err != nil {
				return nil, err
			}
		case "duration", "d":
			v, err := need()
			if err != nil {
				return nil, err
			}
			d, err := parseDuration(v)
			if err != nil {
				return nil, err
			}
			o.duration, durSet = d, true
		case "only", "o":
			v, err := need()
			if err != nil {
				return nil, err
			}
			for _, s := range strings.Split(v, ",") {
				s = strings.ToLower(strings.TrimSpace(s))
				switch s {
				case "":
					continue
				case "network":
					s = "net"
				case "storage", "io":
					s = "disk"
				case "memory", "ram":
					s = "mem"
				}
				if !contains(sections, s) {
					return nil, fmt.Errorf("--only: unknown section %q (cpu,mem,disk,net,ip)", s)
				}
				o.only[s] = true
			}
		case "json", "j":
			o.jsonOut = opt()
		case "md", "markdown":
			o.mdOut = opt()
		case "plain":
			o.plain = true
		case "no-color", "nocolor":
			o.color = "never"
		case "color", "colour":
			v := "always"
			if hasVal {
				v = strings.ToLower(val)
			} else if i+1 < len(args) && contains([]string{"auto", "always", "never"}, strings.ToLower(args[i+1])) {
				i++
				v = strings.ToLower(args[i])
			}
			if !contains([]string{"auto", "always", "never"}, v) {
				return nil, fmt.Errorf("--color: want auto, always or never (got %q)", v)
			}
			o.color = v
		case "theme":
			v, err := need()
			if err != nil {
				return nil, err
			}
			v = strings.ToLower(strings.TrimSpace(v))
			if !contains([]string{"auto", "dark", "light"}, v) {
				return nil, fmt.Errorf("--theme: want auto, dark or light (got %q)", v)
			}
			o.theme = v
		case "render":
			v, err := need()
			if err != nil {
				return nil, err
			}
			o.render = v
		case "version", "V":
			o.version = true
		case "help", "h":
			o.help = true
		case "dir":
			v, err := need()
			if err != nil {
				return nil, err
			}
			o.dir = v
		case "dpi":
			o.dpi = "on"
		case "no-dpi":
			o.dpi = "off"
		case "hide-ip":
			o.hideIP = true
		case "show-ip":
			o.hideIP = false
		case "verbose", "v":
			o.verbose = true
		case "mem-max-pct":
			v, err := need()
			if err != nil {
				return nil, err
			}
			n, err := strconv.Atoi(strings.TrimSuffix(strings.TrimSpace(v), "%"))
			if err != nil || n < 0 || n > 90 {
				return nil, fmt.Errorf("--mem-max-pct: want 0..90 (got %q)", v)
			}
			o.memPct = n
			if n == 0 {
				o.memPct = -1
			}
		default:
			return nil, fmt.Errorf("unknown flag --%s (see --help)", name)
		}
	}
	if durSet && profileSet == "" {
		o.profile = "long"
	}
	if durSet && o.profile != "long" {
		return nil, errors.New("--duration only applies to --long")
	}
	if o.profile == "long" && o.duration == 0 {
		o.duration = 2 * time.Hour
	}
	if o.jsonOut == "-" && o.mdOut == "-" {
		return nil, errors.New("--json and --md cannot both write to stdout; give one a file name")
	}
	return o, nil
}

// parseDuration accepts Go durations plus "2h30m", "90" (seconds) and "1d".
func parseDuration(s string) (time.Duration, error) {
	s = strings.TrimSpace(strings.ToLower(s))
	if strings.HasSuffix(s, "d") {
		var n int
		if _, err := fmt.Sscanf(s, "%dd", &n); err == nil && n > 0 {
			return time.Duration(n) * 24 * time.Hour, nil
		}
	}
	if d, err := time.ParseDuration(s); err == nil {
		if d < 10*time.Second {
			return 0, errors.New("--duration must be at least 10s")
		}
		return d, nil
	}
	var n int
	if _, err := fmt.Sscanf(s, "%d", &n); err == nil && fmt.Sprint(n) == s && n >= 10 {
		return time.Duration(n) * time.Second, nil
	}
	return 0, fmt.Errorf("bad --duration %q (examples: 10m, 2h, 90s)", s)
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

func (o *options) want(s string) bool { return len(o.only) == 0 || o.only[s] }

const usage = `tested — honest VPS checker: CPU & oversell, memory, disk, network & bufferbloat, IP cleanliness.

usage: tested [profile] [flags]

profiles:
  --quick            default, ~35 s: system, CPU, memory, disk, nearest speed tests, IP checks
  --full             ~3-5 min: sustained CPU, 1 GiB memory test, disk beyond RAM cache, full mirror matrix, DPI (auto for RU IPs)
  --long             full + monitoring (default 2h): CPU steal/ops samples and smokeping
  --duration D       length of the --long phase (10m, 2h, 1d); implies --long

flags:
  --only LIST        run only these sections: cpu,mem,disk,net,ip (system info is always shown)
  --json [FILE|-]    write the versioned JSON report (schema_version 1); "-" or nothing = stdout
  --md [FILE|-]      write a Markdown report
  --plain            plain text: no boxes, colors or live status line (default when stdout is not a terminal)
  --color WHEN       auto (default), always (force truecolor, e.g. for screenshots), never
  --no-color         same as --color never (also NO_COLOR=1)
  --theme MODE       auto (default, detects light/dark terminal), dark, light (also TESTED_THEME)
  --render FILE      re-render a saved --json report in the terminal (combine with --md / --plain)
  --dir PATH         directory for the disk test file (default: current dir, never tmpfs)
  --mem-max-pct N    RAM oversell touch test: fill at most N% of available RAM (default 25 quick, 75 full; 0 = skip)
  --dpi / --no-dpi   force / skip the DPI & censorship probes (default: auto, Russian IPs only)
  --show-ip          show the full public IP (default: masked to /24 IPv4, /48 IPv6)
  --hide-ip          mask the public IP to /24 (IPv4) and /48 (IPv6) (default)
  -v, --verbose      full grade breakdown and per-core CPU frequencies (for >16 cores)
  --version          print version

run without installing:
  curl -sL tested.netkitty.dev | sh
  curl -sL full.tested.netkitty.dev | sh
  curl -sL tested.netkitty.dev | sh -s -- --only net,ip --json result.json
`
