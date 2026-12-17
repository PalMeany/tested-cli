package report

import (
	"fmt"

	"github.com/PalMeany/tested-cli/internal/cpubench"
	"github.com/PalMeany/tested-cli/internal/disk"
	"github.com/PalMeany/tested-cli/internal/netbench"
)

type diskPhase = disk.Phase
type netResult = netbench.Result

func rates(ss []cpubench.Sample) []float64 {
	out := make([]float64, len(ss))
	for i, s := range ss {
		out[i] = s.Rate
	}
	return out
}

type pingT = netbench.Ping

// diskEngine renders "io_uring QD16 · " for the Disk header (empty for pre-0.2.10 JSON).
func diskEngine(d *disk.Result) string {
	if d.Engine == "" {
		return ""
	}
	if d.QD > 0 {
		return fmt.Sprintf("%s QD%d · ", d.Engine, d.QD)
	}
	return d.Engine + " · "
}

// diskRows lists the disk phases with labels that carry their real queue depth.
func diskRows(d *disk.Result) [][2]any {
	seq := func(base, old string, ph *disk.Phase) string {
		if ph != nil && ph.QD > 0 {
			return fmt.Sprintf("%s QD%d", base, ph.QD)
		}
		return old
	}
	return [][2]any{{seq("seq write 1M", "seq write 1M", d.SeqWrite), d.SeqWrite}, {seq("seq read 1M", "seq read 1M ×4", d.SeqRead), d.SeqRead},
		{"4K rand read QD1", d.RandRead1}, {"4K rand read QD16", d.RandRead}, {"4K rand write QD1", d.RandWrite1}, {"4K rand write QD16", d.RandWrite}}
}
