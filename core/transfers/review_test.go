package transfers

import (
	"os"
	"slices"
	"testing"
	"time"

	"github.com/rclone/rclone-ui/core/i18n"
	"github.com/rclone/rclone-ui/core/internal/testutil"
	"github.com/rclone/rclone-ui/core/operations"
)

func names(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

// What is paused counts in the total, so a transfer with paused files isn't at 100 %.
func TestPercentageCountsPausedFiles(t *testing.T) {
	f := newFixture(t)
	p, _, _ := folderPlan(t, "a", "b", "c", "d")
	p.Config = operations.Options{"bwlimit_file": "200K", "transfers": "1"}
	st := f.plan(p)
	f.listed(st.ID, 4)
	f.s.Hold([]ItemRef{{st.ID, "0/c"}, {st.ID, "0/d"}}, true)
	testutil.Eventually(t, 30*time.Second, "the others copied", func() bool {
		return len(f.pending(st.ID)) == 2
	})
	time.Sleep(1100 * time.Millisecond)
	l := f.s.Live()[st.ID]
	if l.Pct >= 100 || l.TotalBytes != 400<<10 || l.Bytes != 200<<10 {
		t.Errorf("pct %d, %d of %d bytes", l.Pct, l.Bytes, l.TotalBytes)
	}
	f.s.Stop(f.ctx, st.ID)
	f.wait(st.ID)
}

// Retry after a stop offers everything that wasn't copied, not only the file that was in
// progress, and leaves out what was removed.
func TestRetryAfterStopOffersTheRest(t *testing.T) {
	f := newFixture(t)
	p, _, dst := folderPlan(t, "a", "b", "c", "d")
	p.Config = operations.Options{"bwlimit_file": "50K", "transfers": "1"}
	st := f.plan(p)
	f.listed(st.ID, 4)
	f.s.Skip(f.ctx, []ItemRef{{st.ID, "0/b"}})
	f.s.Stop(f.ctx, st.ID)
	f.wait(st.ID)
	again, err := f.s.Retry(f.ctx, st.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := f.wait(again.ID); got.State != StateCompleted {
		t.Errorf("state %s %s", got.State, got.Error)
	}
	if got := names(t, dst); !slices.Equal(got, []string{"a", "c", "d"}) {
		t.Errorf("copied %v", got)
	}
}

// The same for a transfer that was stopped before it ran, and one of several file steps.
func TestRetryAfterStopOfAWaitingTransfer(t *testing.T) {
	f := newFixture(t)
	f.pause(true)
	_, src, dst := folderPlan(t, "a", "b")
	q := planOf(
		operations.Step{Op: operations.OpCopyFile, Src: src, SrcRemote: "a", Dst: ":local,no_clone=true:" + dst, DstRemote: "a"},
		operations.Step{Op: operations.OpCopyFile, Src: src, SrcRemote: "b", Dst: ":local,no_clone=true:" + dst, DstRemote: "b"},
	)
	st := f.plan(q)
	f.s.Stop(f.ctx, st.ID)
	f.wait(st.ID)
	f.pause(false)
	r, err := f.s.Retryable(f.ctx, st.ID)
	if err != nil || len(r.Items) != 2 {
		t.Fatalf("%+v %v", r.Items, err)
	}
}

// A transfer that every file was removed from did nothing, and says that it was stopped.
func TestRemovingEveryFileStops(t *testing.T) {
	for _, out := range []outcome{
		{Errors: []string{""}, Emptied: []int{0}},
		{Errors: []string{"", ""}, Emptied: []int{0}, Skipped: []int{1}},
	} {
		if state, _ := stateOf(i18n.Text{}, out); state != StateStopped {
			t.Errorf("%+v: %s", out, state)
		}
	}
	if state, _ := stateOf(i18n.Text{}, outcome{Errors: []string{"", ""}, Emptied: []int{0}}); state != StateCompleted {
		t.Errorf("one step ran: %s", state)
	}
}
