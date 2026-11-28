package report

import (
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
