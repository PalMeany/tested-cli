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

// Score computes the 0..100 cleanliness score and human notes.
func Score(r *Result) (int, []string) {
	s := 100
	var notes []string
	if r.DNSBL != nil {
		major, minor := 0, 0
		for _, h := range r.DNSBL.Listed {
			if h.Major {
				major++
			} else {
				minor++
			}
		}
		pen := major*25 + minor*8
		if pen > 50 {
			pen = 50
		}
		s -= pen
		if major+minor > 0 {
			notes = append(notes, fmt.Sprintf("listed in %d DNSBL (%d major)", major+minor, major))
		}
	}
	flags := map[string]bool{}
	for _, f := range r.Flags {
		flags[f] = true
	}
	if flags["tor"] {
		s -= 30
		notes = append(notes, "Tor exit")
	}
	if flags["abuser"] {
		s -= 15
		notes = append(notes, "abuse reports")
	}
	if flags["proxy"] || flags["vpn"] {
		s -= 10
		notes = append(notes, "marked as proxy/VPN")
	}
	if r.Hosting {
		s -= 5
	}
	if r.Mismatch {
		s -= 10
		notes = append(notes, "geo databases disagree")
	}
	pen := 0
	var bad []string
	for _, sv := range r.Services {
		switch sv.Status {
		case "blocked", "unsupported", "captcha":
			pen += 6
			bad = append(bad, sv.Name)
		}
	}
	if pen > 30 {
		pen = 30
	}
	s -= pen
	if len(bad) > 0 {
		notes = append(notes, "restricted: "+strings.Join(bad, ", "))
	}
	regionOff := 0
	for _, sv := range r.Services {
		if len(sv.Region) == 2 && r.Country != "" && !strings.EqualFold(sv.Region, r.Country) {
			regionOff++
		}
	}
	if regionOff > 0 {
		s -= 3 * regionOff
		notes = append(notes, fmt.Sprintf("%d service(s) see another region", regionOff))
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
