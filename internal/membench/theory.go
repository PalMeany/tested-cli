package membench

import (
	"encoding/binary"
	"os"
	"regexp"
	"strings"
)

// dimm is one SMBIOS type 17 (Memory Device) record.
type dimm struct {
	SizeMB uint64
	Width  int // data width, bits
	MTs    int // configured speed (or rated speed when not configured)
	Type   string
	Loc    string
	Bank   string
}

var memTypes = map[byte]string{0x12: "DDR", 0x13: "DDR2", 0x18: "DDR3", 0x1A: "DDR4", 0x1B: "LPDDR", 0x1C: "LPDDR2",
	0x1D: "LPDDR3", 0x1E: "LPDDR4", 0x22: "DDR5", 0x23: "LPDDR5"}

// parseDMI walks a raw SMBIOS table (/sys/firmware/dmi/tables/DMI) and returns installed memory devices.
func parseDMI(t []byte) []dimm {
	var out []dimm
	for off := 0; off+4 <= len(t); {
		typ, ln := t[off], int(t[off+1])
		if ln < 4 || off+ln > len(t) {
			break
		}
		s := t[off : off+ln]
		// strings follow the formatted area; the set ends with a double NUL
		i := off + ln
		for i+1 < len(t) && !(t[i] == 0 && t[i+1] == 0) {
			i++
		}
		if i+1 >= len(t) {
			break
		}
		var strs []string
		if i > off+ln {
			strs = strings.Split(string(t[off+ln:i]), "\x00")
		}
		end := i + 2
		str := func(i int) string {
			if i >= 0x04 && i < len(s) && int(s[i]) > 0 && int(s[i]) <= len(strs) {
				return strings.TrimSpace(strs[s[i]-1])
			}
			return ""
		}
		w16 := func(i int) int {
			if i+2 <= len(s) {
				return int(binary.LittleEndian.Uint16(s[i:]))
			}
			return 0
		}
		w32 := func(i int) int {
			if i+4 <= len(s) {
				return int(binary.LittleEndian.Uint32(s[i:]))
			}
			return 0
		}
		if typ == 127 {
			break
		}
		if typ == 17 && ln >= 0x15 {
			d := dimm{Loc: str(0x10), Bank: str(0x11)}
			switch sz := w16(0x0C); {
			case sz == 0 || sz == 0xFFFF:
			case sz == 0x7FFF:
				d.SizeMB = uint64(w32(0x1C) & 0x7FFFFFFF)
			case sz&0x8000 != 0:
				d.SizeMB = uint64(sz&0x7FFF) / 1024
			default:
				d.SizeMB = uint64(sz)
			}
			if dw := w16(0x0A); dw > 0 && dw != 0xFFFF {
				d.Width = dw
			}
			if ln > 0x12 {
				d.Type = memTypes[s[0x12]]
			}
			sp, cf := w16(0x15), w16(0x20)
			if sp == 0xFFFF {
				sp = w32(0x54)
			}
			if cf == 0xFFFF {
				cf = w32(0x58)
			}
			d.MTs = sp
			if cf > 0 {
				d.MTs = cf
			}
			if d.SizeMB > 0 {
				out = append(out, d)
			}
		}
		off = end
	}
	return out
}

var (
	reChan    = regexp.MustCompile(`(?i)CHANNEL\s*[_-]?\s*([A-Z0-9]+)`)
	reChDimm  = regexp.MustCompile(`(?i)(?:^|[^A-Z])DIMM\s*[_-]?\s*([A-Z])\s*[_-]?\d`)
	reChShort = regexp.MustCompile(`(?i)(?:^|[^A-Z])CH\s*[_-]?\s*([A-Z0-9])(?:$|[^A-Z0-9])`)
	reSocket  = regexp.MustCompile(`(?i)(?:CPU|SOCKET|NODE|\bP)\s*[_-]?\s*(\d+)`)
)

// channelKey derives "socket/channel" from bank and device locators ("" if unknown).
func channelKey(d dimm) string {
	ch := ""
	for _, s := range []string{d.Bank, d.Loc} {
		for _, re := range []*regexp.Regexp{reChan, reChShort, reChDimm} {
			if m := re.FindStringSubmatch(s); m != nil {
				ch = strings.ToUpper(m[1])
				break
			}
		}
		if ch != "" {
			break
		}
	}
	if ch == "" {
		return ""
	}
	sock := "0"
	for _, s := range []string{d.Bank, d.Loc} {
		if m := reSocket.FindStringSubmatch(s); m != nil {
			sock = m[1]
			break
		}
	}
	return sock + "/" + ch
}

// theoryFrom computes channels × MT/s × width for DDR3/4/5 DIMMs whose
// channel can be read from the locators. nil when anything is unknown.
func theoryFrom(ds []dimm) *Theory {
	if len(ds) == 0 {
		return nil
	}
	chans := map[string]bool{}
	t := &Theory{DIMMs: len(ds)}
	for _, d := range ds {
		switch d.Type {
		case "DDR3", "DDR4", "DDR5":
		default:
			return nil
		}
		if t.Type == "" {
			t.Type = d.Type
		}
		if d.MTs <= 0 || d.MTs > 20000 {
			return nil
		}
		k := channelKey(d)
		if k == "" {
			return nil
		}
		chans[k] = true
		if t.MTs == 0 || d.MTs < t.MTs {
			t.MTs = d.MTs
		}
		w := d.Width
		if w <= 0 || w > 64 {
			w = 64 // a DDR3/4/5 DIMM channel carries 64 data bits (ECC bits excluded)
		}
		if t.Width == 0 || w < t.Width {
			t.Width = w
		}
	}
	t.Channels = len(chans)
	t.GBps = round(float64(t.Channels)*float64(t.MTs)*float64(t.Width)/8/1000, 1)
	return t
}

func readDMI() []dimm {
	b, err := os.ReadFile("/sys/firmware/dmi/tables/DMI")
	if err != nil {
		return nil
	}
	return parseDMI(b)
}

// theoretical reads SMBIOS (root only) and returns the theoretical bandwidth, or nil.
func theoretical() *Theory { return theoryFrom(readDMI()) }

// dmiTotal is the installed RAM according to SMBIOS (0 if unreadable).
func dmiTotal() uint64 {
	var mb uint64
	for _, d := range readDMI() {
		mb += d.SizeMB
	}
	return mb << 20
}
