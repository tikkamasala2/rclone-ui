package app

import (
	"strings"
	"testing"

	"github.com/rclone/rclone-ui/core/bus"
	"github.com/rclone/rclone-ui/core/transfers"
)

func TestStopAllQuestion(t *testing.T) {
	of := func(state transfers.State, kind transfers.OriginKind) transfers.Transfer {
		return transfers.Transfer{State: state, Origin: transfers.Origin{Kind: kind}}
	}
	page := of(transfers.StateRunning, transfers.OriginPage)
	queued := of(transfers.StateQueued, transfers.OriginCommander)
	stopped := of(transfers.StateStopped, transfers.OriginPage)
	if got := stoppable([]transfers.Transfer{page, queued, stopped}); len(got) != 2 {
		t.Errorf("stoppable: %d, want the running and the queued one", len(got))
	}
	const note = "watchers or schedules"
	for _, c := range []struct {
		name string
		ts   []transfers.Transfer
		note bool
	}{
		{"the user's own", []transfers.Transfer{page, queued}, false},
		{"a watcher's run", []transfers.Transfer{page, of(transfers.StateRunning, transfers.OriginWatcher)}, true},
		{"a schedule's run", []transfers.Transfer{of(transfers.StateQueued, transfers.OriginSchedule)}, true},
	} {
		if got := stopAllQuestion(c.ts, 0); strings.Contains(got, note) != c.note {
			t.Errorf("%s: %q", c.name, got)
		}
	}
}

func TestStopAllQuestionCountsWhatWaits(t *testing.T) {
	finishing := transfers.Transfer{State: transfers.StateRunning, Live: &bus.TransferProgress{
		Transferring: []bus.TransferringFile{{Name: "a", FinishingSince: 1}, {Name: "b"}},
	}}
	got := stopAllQuestion([]transfers.Transfer{finishing}, 27)
	for _, want := range []string{"27 waiting items won't be started.", "1 file has all its data transferred"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q doesn't say %q", got, want)
		}
	}
	if got := stopAllQuestion([]transfers.Transfer{{State: transfers.StateRunning}}, 0); strings.Contains(got, "waiting") || strings.Contains(got, "data") {
		t.Errorf("nothing to add: %q", got)
	}
}
