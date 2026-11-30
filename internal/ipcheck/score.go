package ipcheck

import (
	"fmt"
	"net"
	"sort"
	"strings"
)

// Consensus returns the most frequent country and whether databases disagree.
func Consensus(geo []Geo) (string, map[string]int, bool) {
	m := map[string]int{}
	for _, g := range geo {
		if g.Error == "" && g.Country != "" {
			m[strings.ToUpper(g.Country)]++
		}
	}
	best, bn := "", 0
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if m[k] > bn {
			best, bn = k, m[k]
		}
	}
	return best, m, len(m) > 1
}

// Penalty is one deduction from the 100-point cleanliness score.
type Penalty struct {
	Points int    `json:"points"`
	Text   string `json:"text"`
}

// Penalties lists every deduction from 100 with a human explanation.
func Penalties(r *Result) []Penalty {
	var ps []Penalty
	add := func(pts int, f string, a ...any) { ps = append(ps, Penalty{pts, fmt.Sprintf(f, a...)}) }
	if r.DNSBL != nil {
		major, minor := 0, 0
		var zs []string
		for _, h := range r.DNSBL.Listed {
			if h.Major {
				major++
			} else {
				minor++
			}
			zs = append(zs, h.Zone)
		}
		pen := major*25 + minor*8
		if pen > 50 {
			pen = 50
		}
		if major+minor > 0 {
			add(pen, "listed in %d DNSBL (%d major): %s", major+minor, major, strings.Join(zs, ", "))
		}
	}
	if d := r.DTIH; d != nil && d.Error == "" {
		if d.Listed {
			if len(d.AttackTypes) > 0 {
				add(25, "listed in Kinetio DTIH (%s)", strings.Join(d.AttackTypes, ", "))
			} else {
				add(25, "listed in Kinetio DTIH")
			}
		} else if d.Subnet24Hits >= 3 {
			add(5, "noisy /24 in Kinetio DTIH (%d entries)", d.Subnet24Hits)
		}
	}
	flags := map[string]bool{}
	for _, f := range r.Flags {
		flags[f] = true
	}
	if flags["tor"] {
		add(30, "Tor exit")
	}
	if flags["abuser"] {
		add(15, "abuse reports")
	}
	if flags["proxy"] || flags["vpn"] {
		add(10, "marked as proxy/VPN")
	}
	if r.Mismatch {
		add(10, "geo databases disagree (%s)", countries(r.Countries))
	}
	pen := 0
	var bad []string
	for _, sv := range r.Services {
		switch sv.Status {
		case "blocked", "unsupported", "captcha":
			pen += 6
			bad = append(bad, sv.Name+" ("+sv.Status+")")
		}
	}
	if pen > 30 {
		pen = 30
	}
	if len(bad) > 0 {
		add(pen, "restricted: %s", strings.Join(bad, ", "))
	}
	var off []string
	for _, sv := range r.Services {
		if len(sv.Region) == 2 && r.Country != "" && !strings.EqualFold(sv.Region, r.Country) {
			off = append(off, sv.Name+" → "+strings.ToUpper(sv.Region))
		}
	}
	if len(off) > 0 {
		add(3*len(off), "%d service(s) see another region: %s", len(off), strings.Join(off, ", "))
	}
	if r.Hosting {
		add(5, "hosting / datacenter IP")
	}
	return ps
}

func countries(m map[string]int) string {
	type kv struct {
		k string
		v int
	}
	var xs []kv
	for k, v := range m {
		xs = append(xs, kv{k, v})
	}
	sort.Slice(xs, func(i, j int) bool {
		if xs[i].v != xs[j].v {
			return xs[i].v > xs[j].v
		}
		return xs[i].k < xs[j].k
	})
	var out []string
	for _, x := range xs {
		out = append(out, fmt.Sprintf("%s×%d", x.k, x.v))
	}
	return strings.Join(out, " ")
}

// Score computes the 0..100 cleanliness score and human notes.
func Score(r *Result) (int, []string) {
	s := 100
	var notes []string
	for _, p := range Penalties(r) {
		s -= p.Points
		notes = append(notes, p.Text)
	}
	if s < 0 {
		s = 0
	}
	return s, notes
}

// Mask hides the host part of the public IPs everywhere in the result.
func Mask(r *Result) {
	if r == nil {
		return
	}
	m4 := MaskIP(r.IPv4)
	m6 := MaskIP(r.IPv6)
	rep := func(s string) string {
		if r.IPv4 != "" {
			s = strings.ReplaceAll(s, r.IPv4, m4)
		}
		if r.IPv6 != "" {
			s = strings.ReplaceAll(s, r.IPv6, m6)
		}
		return s
	}
	for i := range r.Geo {
		r.Geo[i].IP = rep(r.Geo[i].IP)
	}
	for i := range r.Services {
		r.Services[i].Detail = rep(r.Services[i].Detail)
	}
	if r.DTIH != nil {
		r.DTIH.MatchNetwork = rep(r.DTIH.MatchNetwork)
		if r.DTIH.Subnet24 != "" {
			if ip, _, ok := strings.Cut(r.DTIH.Subnet24, "/"); ok {
				r.DTIH.Subnet24 = MaskIP(ip) + "/24"
			}
		}
		for i := range r.DTIH.ASNSample {
			r.DTIH.ASNSample[i] = rep(r.DTIH.ASNSample[i])
		}
	}
	if r.RDNS != "" {
		r.RDNS = "(hidden)"
	}
	r.IPv4, r.IPv6 = m4, m6
}

// MaskIP keeps the /16 of IPv4 and the /32 of IPv6.
func MaskIP(s string) string {
	ip := net.ParseIP(s)
	if ip == nil {
		return s
	}
	if v4 := ip.To4(); v4 != nil {
		return fmt.Sprintf("%d.%d.*.*", v4[0], v4[1])
	}
	p := strings.Split(ip.String(), ":")
	if len(p) >= 2 {
		return p[0] + ":" + p[1] + ":*"
	}
	return "*"
}
