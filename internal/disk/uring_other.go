//go:build !linux

package disk

import "os"

func ringIO(func() bool, *os.File, int, int, bool, func() (int64, bool), func()) ([]float64, int64, error) {
	return nil, 0, errRingSetup{errNoRingPlatform}
}

func probeRing(*os.File) error { return errRingSetup{errNoRingPlatform} }
