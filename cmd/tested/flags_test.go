package main

import (
	"testing"
	"time"
)

func TestParseArgs(t *testing.T) {
	o, err := parseArgs(nil)
	if err != nil || o.profile != "quick" || o.jsonOut != "" {
		t.Fatalf("%+v %v", o, err)
	}
	o, err = parseArgs([]string{"--full", "--only", "cpu,net", "--json", "--md", "r.md"})
	if err != nil || o.profile != "full" || !o.only["cpu"] || o.only["disk"] || o.jsonOut != "-" || o.mdOut != "r.md" {
		t.Fatalf("%+v %v", o, err)
	}
	o, err = parseArgs([]string{"--duration", "10m"})
	if err != nil || o.profile != "long" || o.duration != 10*time.Minute {
		t.Fatalf("%+v %v", o, err)
	}
	o, err = parseArgs([]string{"--long"})
	if err != nil || o.duration != 2*time.Hour {
		t.Fatalf("%+v %v", o, err)
	}
	o, err = parseArgs([]string{"--json=-", "--plain"})
	if err != nil || o.jsonOut != "-" || !o.plain {
		t.Fatalf("%+v %v", o, err)
	}
	for in, want := range map[string]string{"--color": "always", "--color=never": "never", "--no-color": "never", "--plain": "auto"} {
		o, err = parseArgs([]string{in})
		if err != nil || o.color != want {
			t.Errorf("%s: %+v %v", in, o, err)
		}
	}
	o, err = parseArgs([]string{"--color", "always", "--render", "r.json"})
	if err != nil || o.color != "always" || o.render != "r.json" {
		t.Fatalf("%+v %v", o, err)
	}
	for _, bad := range [][]string{{"--color=rainbow"}, {"--render"}, {"--full", "--long"}, {"--only", "gpu"}, {"--json", "--md"}, {"--quick", "--duration", "5m"}, {"--wat"}, {"--duration", "1s"}} {
		if _, err := parseArgs(bad); err == nil {
			t.Errorf("%v: expected error", bad)
		}
	}
}

func TestParseDuration(t *testing.T) {
	for in, want := range map[string]time.Duration{"10m": 10 * time.Minute, "2h": 2 * time.Hour, "1d": 24 * time.Hour, "90": 90 * time.Second} {
		if got, err := parseDuration(in); err != nil || got != want {
			t.Errorf("%s: %v %v", in, got, err)
		}
	}
}

func TestVerboseFlag(t *testing.T) {
	for _, a := range []string{"-v", "--verbose"} {
		o, err := parseArgs([]string{a})
		if err != nil || !o.verbose {
			t.Fatalf("%s: %+v %v", a, o, err)
		}
	}
	if o, _ := parseArgs([]string{"-V"}); !o.version || o.verbose {
		t.Fatalf("-V must stay --version")
	}
}

func TestIPMaskFlags(t *testing.T) {
	o, err := parseArgs(nil)
	if err != nil || !o.hideIP {
		t.Fatalf("hideIP should default to true: %+v %v", o, err)
	}
	o, err = parseArgs([]string{"--show-ip"})
	if err != nil || o.hideIP {
		t.Fatalf("--show-ip should disable hideIP: %+v %v", o, err)
	}
	o, err = parseArgs([]string{"--show-ip", "--hide-ip"})
	if err != nil || !o.hideIP {
		t.Fatalf("--hide-ip should re-enable hideIP: %+v %v", o, err)
	}
}
