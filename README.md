# tested

**tested** is an honest VPS checker in one static Go binary — no fio, sysbench,
speedtest-cli or iperf3 to download. It answers the questions a provider's spec sheet
does not: is the CPU oversold, how fast is the RAM really, does the disk survive past the RAM cache, how does the
network behave under load, and how "clean" is the IP — which country Google, YouTube,
ChatGPT, Netflix and others think you are in.

```sh
curl -sL tested.netkitty.dev | sh            # quick, ~30 s
curl -sL full.tested.netkitty.dev | sh       # --full, ~3-5 min
curl -sL long.tested.netkitty.dev | sh       # --long, full + 2 h of monitoring
```

The one-liner downloads the release binary for your architecture (linux amd64/arm64),
verifies it against `SHA256SUMS`, runs it from a temp directory and removes it afterwards.
Arguments are passed through:

```sh
curl -sL tested.netkitty.dev | sh -s -- --only net,ip --json result.json
curl -sL full.tested.netkitty.dev | sh -s -- --md - > report.md
curl -sL long.tested.netkitty.dev | sh -s -- --duration 30m
curl -sL tested.netkitty.dev | sh -s -- --install        # keep it in /usr/local/bin (or ~/.local/bin)
TESTED_VERSION=v0.2.1 sh -c 'curl -sL tested.netkitty.dev | sh'   # pin a release
```

## What is measured

| section | quick (default) | `--full` |
|---|---|---|
| **system** | CPU model, cores/threads/sockets, base/current frequency, flags, RAM/swap, virtualization (KVM, LXC, OpenVZ, Xen, VMware, Hyper-V, bare metal…), kernel, OS, TCP congestion control + qdisc, IPv4/IPv6, uptime, load | same |
| **cpu** | deterministic pure-Go kernels (sha256, AES-GCM, prime sieve) on 1 and N threads, scaling, **steal %** sampled from `/proc/stat` during the load, frequency before/under load | + 75 s sustained all-core load: ops/s curve, first-10 s vs last-20 s drop (throttling after burst), steal avg/max |
| **mem** | RAM bandwidth STREAM-style (read / write / copy) on a 512 MiB buffer (≤25% of free RAM) on 1 and N threads, GB/s and scaling; random-access latency by pointer chasing over a random cycle of 64-byte lines: L1 16 KiB, L2 256 KiB, L3 4 MiB and RAM 256 MiB (ns). A: ≥12 GB/s read on one thread and ≤150 ns RAM latency (KVM nested paging adds ~20–30 ns to bare metal) | 1 GiB buffer, longer passes (~10 s) |
| **disk** | 1 GiB file (capped by free space), `O_DIRECT` (falls back to `O_DSYNC`/fsync where the FS refuses it), real queue depth via `io_uring` on Linux (sync threads elsewhere or when io_uring is blocked; `TESTED_DISK_ENGINE=sync` forces them): seq 1M write/read at QD8, 4K random read/write at QD1 and QD16 — IOPS and p50/p95/p99 latency | file sized past RAM (capped by free space), write curve: burst vs sustained |
| **net** | TCP-connect RTT/loss/jitter to 19 mirrors, download from the nearest mirror + one in the other macro-region (RU ↔ rest), upload to the nearest sink, **latency under load** (bufferbloat) | one mirror per location both ways, more streams, longer runs |
| **ip** | ASN/org, rDNS, 7 geolocation databases compared (mismatch detection), hosting/proxy/VPN/Tor flags, 12 DNSBLs, 13 service probes | 8 geo DBs, 24 DNSBLs, 22 service probes |
| **dpi** | auto for Russian IPs, `--dpi` to force: SNI filtering, TSPU "16 KB freeze" to foreign hosting, Telegram MTProto handshake | same, more targets |
| **long** | — | `--long` / `--duration`: full, then CPU steal/ops samples every 30 s (noisy neighbours) and a 1 Hz TCP smokeping to the nearest target per region, with spikes, loss bursts, jitter and per-interval summary |

The test file is always removed — on normal exit, on error and on Ctrl-C/SIGTERM.
The first Ctrl-C stops the current step and still prints partial results.

### Mirrors

Checked live from Linux VPSes (Warsaw and Frankfurt) on 2026-11-28; plain HTTP(S) large
files or the Ookla server HTTP API (`:8080/download?size=N`, `POST /upload`):

| location | mirrors |
|---|---|
| Moscow | ProCloud (Ookla), FDCservers (Ookla), Hostkey |
| St Petersburg | Selectel |
| Frankfurt / Falkenstein | FDCservers (Ookla), Hetzner FSN1 |
| Amsterdam | RETN (Ookla), NovoServe (Ookla) |
| Helsinki | Hetzner HEL1, Telia (Ookla) |
| Warsaw | Orange Polska (Ookla), FDCservers (Ookla) |
| London | Clouvider, UK Dedicated Servers (Ookla) |
| USA | Clouvider NYC, Hetzner Ashburn |
| Singapore | Hetzner SIN, SIMBA (Ookla) |
| anycast | Cloudflare speed (`__down` / `__up`) |

Dropped after testing: Leaseweb (IPv6-only endpoints now), most Russian ISP Ookla nodes
(MTS, Rostelecom, ER-Telecom… refuse foreign clients), Hivelocity FRA (HTTP 500).

### How services see the IP

Google (account signup region), Google Search (captcha `/sorry/`), YouTube (region and the
serving CDN node), ChatGPT (region + iOS endpoint "unsupported country"/VPN block),
OpenAI API (`unsupported_country_region_territory`), Claude, Gemini, Netflix (fast.com
region + a licensed title to detect "originals only"), Spotify (signup allowed),
Instagram (reachable / challenge / 429), Cloudflare (country + PoP), Reddit (network block);
in `--full` also TikTok, Twitch, Apple, Microsoft, Steam, Ookla, JetBrains, Anthropic API,
Grok API. Regions that differ from the geo consensus are highlighted and lower the score.

Geolocation databases: ipinfo.io, ip-api.com, ipwho.is, ipquery.io, MaxMind GeoLite (via
ifconfig.co), IP2Location, GeoJS (+ country.is in full). Spamhaus refuses big public
resolvers; such answers (`127.255.255.x`) are reported as "refused" and not counted.

Ideas and endpoints were taken (and re-verified) from
[vernette/ipregion](https://github.com/vernette/ipregion),
[vernette/censorcheck](https://github.com/vernette/censorcheck),
[xykt/IPQuality](https://github.com/xykt/IPQuality) (IP.Check.Place),
yabs.sh, bench.sh, bench.tlab.pw / speed.tlab.pw and the bench.openode checker.

## Output

![tested-cli v0.1.0 vs v0.2.0](docs/before-after.png)

On a terminal (v0.2.0+):

- gradient header and a **host card** (CPU, RAM, disk, IP, geo, AS, OS/kernel, virtualization);
- every section in a rounded box with the area grade in the top edge: muted keys, bold values,
  score bars `▰▰▰▱▱` tinted red → yellow → green with ✓ / ⚠ / ✗, sparklines `▁▂▃▅▇`;
- mirror table with country code, city, ping, RTT sparkline, jitter, loss, ↓/↑ Mbps;
- a final **verdict card**: big A–F letter, area grades, top 3 pros and top 3 cons;
- live spinner on stderr: stage, stage timer · total timer, `✓system ✓cpu ●disk ○net ○ip`;
- truecolor (24-bit) when the terminal says so (`COLORTERM=truecolor`), 256 colors otherwise;
  layout is capped at 96 columns and adapts down to 40.

Plain mode — `--plain`, or automatically when stdout is not a terminal (pipes, files, CI) —
prints simple aligned tables without any escape codes or box characters, plus:

```
Verdict · tested v0.2.1 · quick · 25s
  CPU   A   2620/5079 pts · steal 0.3%
  Mem   A   18.4 GB/s 1T · 31.5 GB/s 16T · 105 ns
  Disk  B   44.2k/48.0k IOPS 4K · 10.09 GB/s
          ↳ 4K rand read 44.2k IOPS (<50k for A) → B
  Net   A   7.82 Gbps↓ 17.20 Gbps↑ · bloat +1 ms
  IP    D   57/100 · PL · hosting · 1 DNSBL · 22/22 services ok
          ↳ −25 listed in 1 DNSBL (1 major): b.barracudacentral.org
          ↳ −10 geo databases disagree (PL×7 IQ×1)

Overall B · Good — solid server with minor caveats
  ↳ pulled down by IP D: −25 listed in 1 DNSBL (1 major): b.barracudacentral.org
  + No CPU steal (max 0.3%) — no signs of oversell
  - IP listed in 1 DNSBL: b.barracudacentral.org
```

Every area below A says why, with the number and the threshold it missed (IP lists each
deduction from 100). `-v` / `--verbose` expands the full breakdown: every reason, what each
area needs for an A, and how the overall grade was computed
(`mean(CPU A, Disk B, Net A, IP D) = 4.00 → B`; one area can cap it at worst+2). The same goes
to JSON as `overall.formula` / `overall.reasons`. On a terminal the version line and the
"save it" hint sit under the Verdict card, so the card screenshots clean.

`NO_COLOR=1` / `--color never` on a terminal keeps the boxed layout with zero ANSI escapes;
`--color always` forces truecolor even into a pipe (screenshots: `tested --render r.json --color always | freeze`).

- `--json [file|-]` — versioned report (`"schema_version": 1`) with every raw metric,
  per-section timings, verdicts and `overall` (grade, pros, cons), meant for a future web view and A/B comparison;
- `--md [file|-]` — the same tables in Markdown. With `-` the report goes to stdout and the
  live output to stderr.

CPU score: 1000 points ≈ one AMD EPYC Milan vCPU on the same kernels.

## Flags

```
--quick | --full | --long      profile (quick is the default)
--duration 10m                 length of the --long phase (implies --long), default 2h
--only cpu,mem,disk,net,ip     run only these sections (system info is always collected)
--json [FILE|-]  --md [FILE|-] reports
--plain                        plain tables, no boxes/colors/spinner (auto when stdout is not a TTY)
--color auto|always|never      colors (NO_COLOR is honoured; --no-color = never)
--render FILE                  re-render a saved --json report (add --md, --plain, --color)
--dir PATH                     where to put the disk test file (default: current dir)
--dpi | --no-dpi               force / skip DPI probes (default: auto for Russian IPs)
--show-ip                      show full public IP (default: masked to /24 IPv4, /48 IPv6)
--hide-ip                      mask public IP to /24 (IPv4) and /48 (IPv6) (default)
-v, --verbose                  full grade breakdown in the verdict
--version
```

## Build

Go 1.24+, no cgo; the only dependency is [lipgloss](https://github.com/charmbracelet/lipgloss) for the terminal UI.

```sh
make build        # ./tested for the host (macOS builds too, for development)
make test vet     # go test ./... and vet for linux/amd64, linux/arm64
make sums         # dist/tested-{linux,darwin}-{amd64,arm64} + dist/SHA256SUMS
make site         # site/run.sh, full.sh, long.sh from run.sh
```

## Deployment

`site/` is served by nginx: `curl`, `wget`, `fetch`, HTTPie and other non-browser clients get
`run.sh` / `full.sh` / `long.sh` (`text/x-shellscript`) depending on the subdomain, browsers
get `index.html`. See `deploy/nginx.conf`.

## License

MIT
