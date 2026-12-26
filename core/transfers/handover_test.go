package transfers

import (
	"slices"
	"testing"

	"github.com/rclone/rclone-ui/core/bus"
	"github.com/rclone/rclone-ui/core/operations"
)

// The last speed stands in for a folder that has just started, and for no longer than that: when
// nothing moves, the speed falls to 0.
func TestStandIn(t *testing.T) {
	var held int
	var got []float64
	last := 100.0
	for range 5 {
		last = standIn(0, last, &held, true)
		got = append(got, last)
	}
	if want := []float64{100, 100, 0, 0, 0}; !slices.Equal(got, want) {
		t.Errorf("%v, want %v", got, want)
	}
	if v := standIn(50, 100, &held, false); v != 50 {
		t.Errorf("%v with every folder measured, want 50", v)
	}
}

// Folders that run one after another show no gap in the speed where one hands over to the next.
func TestSpeedHoldsAtAHandOver(t *testing.T) {
	f := newFixture(t)
	p := foldersOf(t, operations.OpMove, 4, 1, 600<<10, operations.Options{"bwlimit_file": "200K", "transfers": 1})
	p.Concurrency = 1
	st := f.plan(p, moving)
	f.wait(st.ID)
	moving, seen := false, 0
	for _, ev := range f.published(bus.TransfersProgress) {
		p, ok := ev.Data.(bus.TransfersProgressData).Items[st.ID]
		// The last file's end is no hand-over.
		if !ok || p.Bytes > 4*600<<10-200<<10 {
			continue
		}
		if moving = moving || p.Speed > 0; moving {
			seen++
			if p.Speed < 100<<10 {
				t.Errorf("%.0f bytes a second after %d bytes", p.Speed, p.Bytes)
			}
		}
	}
	if seen < 6 {
		t.Errorf("seen %d times", seen)
	}
}
