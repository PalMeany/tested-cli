// Command tested is an honest VPS checker.
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/PalMeany/tested-cli/internal/app"
	"github.com/PalMeany/tested-cli/internal/cleanup"
	"github.com/PalMeany/tested-cli/internal/cpubench"
	"github.com/PalMeany/tested-cli/internal/disk"
	"github.com/PalMeany/tested-cli/internal/ipcheck"
	"github.com/PalMeany/tested-cli/internal/long"
	"github.com/PalMeany/tested-cli/internal/netbench"
	"github.com/PalMeany/tested-cli/internal/report"
	"github.com/PalMeany/tested-cli/internal/stats"
	"github.com/PalMeany/tested-cli/internal/sysinfo"
	"github.com/PalMeany/tested-cli/internal/ui"
)

func main() {
	o, err := parseArgs(os.Args[1:])
	if err != nil {
		fmt.Fprintln(os.Stderr, "tested:", err)
		os.Exit(2)
	}
	if o.help {
		fmt.Print(usage)
		return
	}
	if o.version {
		fmt.Println(app.Name, app.Version)
		return
	}
	os.Exit(run(o))
}

func run(o *options) int {
	// where does the human-readable report go?
	human := io.Writer(os.Stdout)
	humanTTY := ui.IsTTY(os.Stdout)
	if o.jsonOut == "-" || o.mdOut == "-" {
		human, humanTTY = os.Stderr, ui.IsTTY(os.Stderr)
	}
	errTTY := ui.IsTTY(os.Stderr)
	ui.Color = humanTTY && !o.noColor && !o.plain && os.Getenv("NO_COLOR") == "" && os.Getenv("TERM") != "dumb"
	live := ui.NewLive(os.Stderr, errTTY && !o.plain && os.Getenv("TERM") != "dumb", false)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sig := make(chan os.Signal, 2)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	go func() {
		<-sig
		live.Restore()
		fmt.Fprintln(os.Stderr, "\ntested: interrupted — finishing current step and printing partial results (Ctrl-C again to quit)")
		cancel()
		<-sig
		live.Restore()
		cleanup.All()
		os.Exit(130)
	}()
	defer cleanup.All()

	r := &report.Report{SchemaVersion: app.SchemaVersion, Tool: app.Name, Version: app.Version, Profile: o.profile, Started: time.Now().UTC(), Timings: map[string]float64{}}
	for _, s := range sections {
		if o.only[s] {
			r.Only = append(r.Only, s)
		}
	}
	full := o.profile != "quick"
	timed := func(name string, f func()) {
		if ctx.Err() != nil {
			return
		}
		t := time.Now()
		f()
		r.Timings[name] = stats.Round(time.Since(t).Seconds(), 2)
	}
	show := func(tables []report.Table) {
		var b strings.Builder
		for _, t := range tables {
			t.Text(&b)
		}
		live.Print(human, b.String())
	}
	header := fmt.Sprintf("%s %s · profile %s", ui.Bold("tested"), app.Version, o.profile)
	if o.profile == "long" {
		header += " · " + o.duration.String()
	}
	live.Print(human, header+ui.Dim("  · "+app.Repo)+"\n")

	timed("system", func() {
		live.Phase("system", "collecting host info")
		r.System = sysinfo.Collect(ctx)
	})
	show(sectionTables(r, "System"))

	if o.want("cpu") {
		timed("cpu", func() {
			co := cpubench.Options{SingleDur: time.Second, MultiDur: 1500 * time.Millisecond, Progress: func(s string) { live.Phase("cpu", s) }}
			if full {
				co.SingleDur, co.MultiDur, co.SustainedDur = 3*time.Second, 4*time.Second, 75*time.Second
				co.Progress = func(s string) {
					if strings.HasPrefix(s, "sustained") {
						live.Tick(s)
						return
					}
					live.Phase("cpu", s)
				}
			}
			r.CPU = cpubench.RunSuite(ctx, co)
		})
		show(sectionTables(r, "CPU"))
	}
	if o.want("disk") {
		timed("disk", func() {
			do := disk.Options{Dir: o.dir, TargetBytes: 256 << 20, WriteCap: 6 * time.Second, PhaseDur: 1500 * time.Millisecond,
				Progress: func(s string) { progress(live, "disk", s) }}
			if full {
				do.AdaptiveRAM = r.System.RAMBytes
				do.TargetBytes, do.WriteCap, do.PhaseDur, do.Curve = 1<<30, 60*time.Second, 5*time.Second, true
			}
			r.Disk = disk.Run(ctx, do)
		})
		show(sectionTables(r, "Disk"))
	}
	if o.want("net") {
		timed("net", func() {
			r.Net = netbench.Suite(ctx, netbench.SuiteOptions{Full: full, Progress: func(s string) { progress(live, "net", s) }})
		})
		show(sectionTables(r, "Network"))
	}
	if o.want("ip") {
		timed("ip", func() {
			r.IP = ipcheck.Run(ctx, ipcheck.Options{Full: full, DPI: o.dpi, Progress: func(s string) { progress(live, "ip", s) }})
		})
		if o.hideIP {
			ipcheck.Mask(r.IP)
		}
		show(sectionTables(r, "IP", "DPI"))
	}
	if o.profile == "long" && ctx.Err() == nil {
		timed("long", func() {
			targets := netbench.LongTargets(r.Net)
			live.Phase("long", fmt.Sprintf("monitoring for %s (Ctrl-C to stop early)", o.duration))
			r.Long = long.Run(ctx, long.Options{Duration: o.duration, Targets: targets, Progress: func(s string) { live.Tick(s) }})
		})
		show(sectionTables(r, "Long"))
	}
	live.Done()
	r.Finished = time.Now().UTC()
	r.Seconds = stats.Round(r.Finished.Sub(r.Started).Seconds(), 1)
	if ctx.Err() != nil {
		r.Errors = append(r.Errors, "interrupted by user — partial results")
	}
	r.Grade()
	var vb strings.Builder
	r.WriteVerdict(&vb)
	io.WriteString(human, vb.String())

	code := 0
	if o.jsonOut != "" {
		if err := writeOut(o.jsonOut, r.WriteJSON); err != nil {
			fmt.Fprintln(os.Stderr, "tested: json:", err)
			code = 1
		} else if o.jsonOut != "-" {
			fmt.Fprintln(human, ui.Dim("JSON report → "+o.jsonOut))
		}
	}
	if o.mdOut != "" {
		if err := writeOut(o.mdOut, func(w io.Writer) error { r.WriteMarkdown(w); return nil }); err != nil {
			fmt.Fprintln(os.Stderr, "tested: md:", err)
			code = 1
		} else if o.mdOut != "-" {
			fmt.Fprintln(human, ui.Dim("Markdown report → "+o.mdOut))
		}
	}
	if ctx.Err() != nil && code == 0 {
		code = 130
	}
	return code
}

// progress: messages with live counters update the status line; others start a phase.
func progress(l *ui.Live, section, s string) {
	if strings.Contains(s, "MB/s") || strings.Contains(s, "Mbps") || strings.Contains(s, "MiB  ") {
		l.Tick(s)
		return
	}
	l.Phase(section, s)
}

func sectionTables(r *report.Report, prefixes ...string) []report.Table {
	var out []report.Table
	for _, t := range r.Tables() {
		for _, p := range prefixes {
			if strings.HasPrefix(t.Title, p) {
				out = append(out, t)
				break
			}
		}
	}
	return out
}

func writeOut(dst string, f func(io.Writer) error) error {
	if dst == "-" {
		return f(os.Stdout)
	}
	fh, err := os.Create(dst)
	if err != nil {
		return err
	}
	if err := f(fh); err != nil {
		fh.Close()
		return err
	}
	return fh.Close()
}
