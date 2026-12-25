package corestate

import (
	"time"

	"github.com/rclone/rclone-ui/core/bus"
)

type Sum struct {
	Running int
	// Paused counts the ones that are paused with nothing in progress. They aren't in the rest.
	Paused int
	// Pct is the percentage of their bytes done, or -1 while none of them knows its total.
	Pct int
	// Speed is their combined speed in bytes per second.
	Speed float64
	// Left is the time until the last of them ends, or 0 while any of them can't tell.
	Left time.Duration
}

func SumProgress(ps []*bus.TransferProgress) Sum {
	out := Sum{Pct: -1}
	var done, total, eta int64
	known := true
	growing, unknown, pending := false, false, false
	for _, p := range ps {
		if p == nil {
			continue
		}
		if Idle(p) {
			out.Paused++
			continue
		}
		out.Running++
		growing = growing || p.Listing > 0
		// Without a total, a transfer says more bytes are done than there are, or, before it
		// has moved any, only how many items it has.
		unknown = unknown || p.Bytes > p.TotalBytes || !p.SizesKnown && p.Items > 0
		pending = pending || p.Waiting+p.Held > 0
		done += p.Bytes
		total += p.TotalBytes
		out.Speed += p.Speed
		if p.ETASeconds != nil {
			eta = max(eta, *p.ETASeconds)
		} else {
			known = false
		}
	}
	// A share of a total that still grows would run backwards, and nothing is done while
	// something waits or is paused.
	if total > 0 && !growing && !unknown {
		out.Pct = int(min(done*100/total, 100))
		if pending {
			out.Pct = min(out.Pct, 99)
		}
	}
	if out.Running > 0 && known {
		out.Left = time.Duration(eta) * time.Second
	}
	return out
}
