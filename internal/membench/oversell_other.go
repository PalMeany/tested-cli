//go:build !linux

package membench

import "context"

func collectOversell(ctx context.Context, ov *Oversell, o Options, readRef float64, prog func(string)) {
	ov.Note = "oversell checks need Linux (/proc, /sys)"
}
