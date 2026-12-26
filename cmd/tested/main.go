// Command tested is an honest VPS checker.
package main

import (
	"context"
	"encoding/json"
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
	"github.com/PalMeany/tested-cli/internal/membench"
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

// out describes where and how the human-readable report is written.
type out struct {
	w     io.Writer
	width int
}

func setupOutput(o *options) (out, *ui.Live) {
	human, hf := io.Writer(os.Stdout), os.Stdout
	if o.jsonOut == "-" || o.mdOut == "-" {
		human, hf = os.Stderr, os.Stderr
	}
	tty := ui.IsTTY(hf)
	light := false
	if o.theme == "auto" {
		light = ui.DetectLight(tty)
	}
	ui.Setup(ui.Decide(ui.Options{ColorMode: o.color, Theme: o.theme, Plain: o.plain, TTY: tty, Light: light}))
	errTTY := ui.IsTTY(os.Stderr) && !o.plain && os.Getenv("TERM") != "dumb"
	live := ui.NewLive(os.Stderr, errTTY, false)
	return out{w: human, width: ui.Width(ui.TermWidth(hf))}, live
}

func run(o *options) int {
	if o.render != "" {
		return renderSaved(o)
	}
	h, live := setupOutput(o)
	human := h.w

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
	steps := []string{"system"}
	for _, s := range sections {
		if o.want(s) {
			steps = append(steps, s)
		}
	}
	if o.profile == "long" {
		steps = append(steps, "long")
	}
	live.Steps(steps...)
	full := o.profile != "quick"
	timed := func(name string, f func()) {
		if ctx.Err() != nil {
			return
		}
		t := time.Now()
		f()
		r.Timings[name] = stats.Round(time.Since(t).Seconds(), 2)
		live.Complete(name)
	}
	show := func(keys ...string) {
		if ui.Fancy {
			live.Print(human, r.PrettyVerbose(h.width, o.verbose, keys...))
			return
		}
		var b strings.Builder
		for _, t := range sectionTables(r, keys...) {
			t.Text(&b)
		}
		live.Print(human, b.String())
	}
	extra := ""
	if o.profile == "long" {
		extra = o.duration.String()
	}
	if ui.Fancy {
		live.Print(human, report.Header(app.Version, o.profile, extra, h.width))
	} else {
		header := fmt.Sprintf("%s %s · profile %s", ui.Bold("tested"), app.Version, o.profile)
		if extra != "" {
			header += " · " + extra
		}
		live.Print(human, header+ui.Dim("  · "+strings.TrimPrefix(app.Site, "https://"))+"\n")
	}

	var quick *ipcheck.Geo
	timed("system", func() {
		live.Phase("system", "collecting host info")
		done := make(chan struct{})
		if ui.Fancy {
			go func() {
				defer close(done)
				g := ipcheck.Quick(ctx)
				if o.hideIP {
					g.IP = ipcheck.MaskIP(g.IP)
				}
				quick = &g
			}()
		} else {
			close(done)
		}
		r.System = sysinfo.Collect(ctx)
		<-done
	})
	if ui.Fancy {
		live.Print(human, r.HostCard(quick, h.width))
	} else {
		show("system")
	}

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
		r.Grade()
		show("cpu")
	}
	if o.want("mem") {
		timed("mem", func() {
			free := r.System.RAMAvailable
			if free == 0 {
				free = r.System.RAMBytes / 2
			}
			r.Mem = membench.Run(ctx, membench.Options{Full: full, Long: o.profile == "long", FreeBytes: free, RAMTotal: r.System.RAMBytes,
				Virt: r.System.Virt, MaxPct: o.memPct, Progress: func(s string) { live.Phase("mem", s) }})
		})
		r.Grade()
		show("mem")
	}
	if o.want("disk") {
		timed("disk", func() {
			do := disk.Options{Dir: o.dir, TargetBytes: 1 << 30, WriteCap: 10 * time.Second, PhaseDur: 1500 * time.Millisecond,
				Progress: func(s string) { progress(live, "disk", s) }}
			if full {
				do.AdaptiveRAM = r.System.RAMBytes
				do.TargetBytes, do.WriteCap, do.PhaseDur, do.Curve = 1<<30, 60*time.Second, 5*time.Second, true
			}
			r.Disk = disk.Run(ctx, do)
		})
		r.Grade()
		show("disk")
	}
	if o.want("net") {
		timed("net", func() {
			r.Net = netbench.Suite(ctx, netbench.SuiteOptions{Full: full, Progress: func(s string) { progress(live, "net", s) }})
		})
		r.Grade()
		show("net")
	}
	if o.want("ip") {
		timed("ip", func() {
			r.IP = ipcheck.Run(ctx, ipcheck.Options{Full: full, DPI: o.dpi, Progress: func(s string) { progress(live, "ip", s) }})
		})
		if o.hideIP {
			ipcheck.Mask(r.IP)
		}
		r.Grade()
		show("ip", "dpi")
	}
	if o.profile == "long" && ctx.Err() == nil {
		timed("long", func() {
			targets := netbench.LongTargets(r.Net)
			live.Phase("long", fmt.Sprintf("monitoring for %s (Ctrl-C to stop early)", o.duration))
			r.Long = long.Run(ctx, long.Options{Duration: o.duration, Targets: targets, Progress: func(s string) { live.Tick(s) }})
		})
		r.Grade()
		show("long")
	}
	live.Done()
	r.Finished = time.Now().UTC()
	r.Seconds = stats.Round(r.Finished.Sub(r.Started).Seconds(), 1)
	if ctx.Err() != nil {
		r.Errors = append(r.Errors, "interrupted by user — partial results")
	}
	r.Grade()
	code := writeReports(o, r, h)
	if ctx.Err() != nil && code == 0 {
		code = 130
	}
	return code
}

// writeReports prints the verdict (card or plain) and writes --json / --md.
func writeReports(o *options, r *report.Report, h out) int {
	var links []string
	if o.jsonOut != "" && o.jsonOut != "-" {
		links = append(links, "JSON report  "+o.jsonOut)
	}
	if o.mdOut != "" && o.mdOut != "-" {
		links = append(links, "Markdown     "+o.mdOut)
	}
	var vb strings.Builder
	if ui.Fancy {
		if len(links) == 0 {
			links = append(links, "save it: --json result.json · --md result.md · "+strings.TrimPrefix(app.Repo, "https://"))
		} else {
			links = append(links, strings.TrimPrefix(app.Repo, "https://"))
		}
		vb.WriteString(r.Final(h.width, links, o.verbose))
	} else {
		r.WriteVerdict(&vb, o.verbose)
		r.WritePlainSummary(&vb, o.verbose)
		fmt.Fprintln(&vb, ui.Dim(app.Repo))
	}
	io.WriteString(h.w, vb.String())

	code := 0
	if o.jsonOut != "" {
		if err := writeOut(o.jsonOut, r.WriteJSON); err != nil {
			fmt.Fprintln(os.Stderr, "tested: json:", err)
			code = 1
		} else if o.jsonOut != "-" && !ui.Fancy {
			fmt.Fprintln(h.w, ui.Dim("JSON report → "+o.jsonOut))
		}
	}
	if o.mdOut != "" {
		if err := writeOut(o.mdOut, func(w io.Writer) error { r.WriteMarkdown(w); return nil }); err != nil {
			fmt.Fprintln(os.Stderr, "tested: md:", err)
			code = 1
		} else if o.mdOut != "-" && !ui.Fancy {
			fmt.Fprintln(h.w, ui.Dim("Markdown report → "+o.mdOut))
		}
	}
	return code
}

// renderSaved re-renders a JSON report written earlier with --json.
func renderSaved(o *options) int {
	b, err := os.ReadFile(o.render)
	if err != nil {
		fmt.Fprintln(os.Stderr, "tested:", err)
		return 1
	}
	r := &report.Report{}
	if err := json.Unmarshal(b, r); err != nil {
		fmt.Fprintln(os.Stderr, "tested: --render:", err)
		return 1
	}
	if o.hideIP {
		ipcheck.Mask(r.IP)
	}
	if o.jsonOut == "-" {
		o.jsonOut = "" // nothing new to write; avoid echoing the same file
	}
	h, live := setupOutput(o)
	live.Done()
	r.Grade()
	io.WriteString(h.w, renderAll(r, h.width, o.verbose))
	return writeReports(o, r, h)
}

// renderAll is the full report body (header, host, sections) without the verdict.
func renderAll(r *report.Report, width int, verbose bool) string {
	var b strings.Builder
	if ui.Fancy {
		b.WriteString(report.Header(r.Version, r.Profile, "", width))
		b.WriteString(r.HostCard(hostGeo(r), width))
		b.WriteString(r.PrettyVerbose(width, verbose, "cpu", "mem", "disk", "net", "ip", "dpi", "long"))
		return b.String()
	}
	fmt.Fprintf(&b, "%s %s · profile %s%s\n", ui.Bold("tested"), r.Version, r.Profile, ui.Dim("  · "+strings.TrimPrefix(app.Site, "https://")))
	for _, t := range r.Tables() {
		t.Text(&b)
	}
	return b.String()
}

// hostGeo rebuilds the host-card IP line from a saved IP section.
func hostGeo(r *report.Report) *ipcheck.Geo {
	if r.IP == nil {
		return nil
	}
	g := &ipcheck.Geo{IP: r.IP.IPv4, Country: r.IP.Country, ASN: r.IP.ASN, Org: r.IP.Org}
	for _, x := range r.IP.Geo {
		if x.Error == "" && x.City != "" && (x.Country == r.IP.Country || r.IP.Country == "") {
			g.City = x.City
			break
		}
	}
	if g.IP == "" {
		g.IP = r.IP.IPv6
	}
	return g
}

// progress: messages with live counters update the status line; others start a phase.
func progress(l *ui.Live, section, s string) {
	if strings.Contains(s, "MB/s") || strings.Contains(s, "Mbps") || strings.Contains(s, "MiB  ") {
		l.Tick(s)
		return
	}
	l.Phase(section, s)
}

var tablePrefix = map[string][]string{"system": {"System"}, "cpu": {"CPU"}, "mem": {"Memory"}, "disk": {"Disk"}, "net": {"Network"}, "ip": {"IP"}, "dpi": {"DPI"}, "long": {"Long"}}

func sectionTables(r *report.Report, keys ...string) []report.Table {
	var prefixes []string
	for _, k := range keys {
		prefixes = append(prefixes, tablePrefix[k]...)
	}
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
