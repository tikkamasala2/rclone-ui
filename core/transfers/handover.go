package transfers

// A folder that has just started has no speed for about a second, while the one that ended no
// longer counts, so the sum would fall, to 0 with one folder at a time, though the bytes go on. For
// that moment the last speed stands in.

import (
	"slices"

	"github.com/rclone/rclone-ui/core/bus"
	"github.com/rclone/rclone-ui/core/operations"
	"github.com/rclone/rclone-ui/core/rclone"
)

// standInTicks is how long the last speed may stand in: a speed of 0 shows after it.
const standInTicks = 2

// steadySpeed gives p the speed of the last tick while a folder that runs has none yet. It is for
// the tick, before ofBoard works out the time left.
func (rn *running) steadySpeed(p *bus.TransferProgress) {
	t, ok := rn.stats.(tally)
	var last float64
	if rn.live != nil {
		last = rn.live.Speed
	}
	p.Speed = standIn(p.Speed, last, &rn.stoodIn, ok && p.Speed < last && t.starting())
}

// standIn returns last in place of speed while starting, for standInTicks ticks in a row, which
// held counts.
func standIn(speed, last float64, held *int, starting bool) float64 {
	if !starting || speed >= last || *held >= standInTicks {
		*held = 0
		return speed
	}
	*held++
	return last
}

// starting reports whether a folder that hasn't ended has no speed: it is listed, or its first
// files haven't been measured.
func (t tally) starting() bool {
	return slices.ContainsFunc(t.rec.StepStats(), func(s operations.StepStats) bool {
		return !s.Ended && activeOnly(rclone.StatsOf(s, false)).Speed == 0
	})
}
