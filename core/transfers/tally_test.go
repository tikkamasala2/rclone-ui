package transfers

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/rclone/rclone/fs/accounting"

	"github.com/rclone/rclone-ui/core/bus"
	"github.com/rclone/rclone-ui/core/internal/testutil"
	"github.com/rclone/rclone-ui/core/operations"
)

func alike(_, file int) string { return strconv.Itoa(file) }

// foldersOf copies or moves n folders of files that have the same names in each.
func foldersOf(t *testing.T, op string, n, files, size int, config operations.Options) *operations.Plan {
	t.Helper()
	p, dst := planOf(), memory()
	for d := range n {
		src := filepath.ToSlash(filepath.Join(t.TempDir(), "f"+strconv.Itoa(d)))
		for i := range files {
			writeFile(t, filepath.Join(src, alike(d, i)), size)
		}
		p.Steps = append(p.Steps, operations.Step{Op: op, Src: src, Dst: fmt.Sprintf("%s/%d", dst, d)})
	}
	p.Config, p.Concurrency = config, n*files
	return p
}

// Every file in progress is listed, with its folder, and their speeds add up to the total.
func TestFilesOfTheSameNameAreAllListed(t *testing.T) {
	for _, op := range []string{operations.OpMove, operations.OpCopy} {
		t.Run(op, func(t *testing.T) {
			f := newFixture(t)
			st := f.plan(foldersOf(t, op, 4, 2, 400<<10, operations.Options{"bwlimit_file": "50K", "transfers": 2}), moving)
			testutil.Eventually(t, 15*time.Second, "all files with their speeds", func() bool {
				live := f.s.Live()[st.ID]
				var names []string
				var sum float64
				for _, tr := range live.Transferring {
					names = append(names, tr.Name)
					sum += tr.Speed
				}
				slices.Sort(names)
				return strings.Join(names, " ") == "f0/0 f0/1 f1/0 f1/1 f2/0 f2/1 f3/0 f3/1" &&
					live.Speed > 200<<10 && math.Abs(sum-live.Speed) < live.Speed/4
			})
			f.stop(st.ID)
			f.wait(st.ID)
		})
	}
}

// The total of copied folders is right from the first file to the last, also when they hold files
// of the same names.
func TestTotalOfCopiedFoldersIsSteady(t *testing.T) {
	f := newFixture(t)
	st := f.plan(foldersOf(t, operations.OpCopy, 6, 3, 200<<10, operations.Options{"bwlimit_file": "60K", "transfers": 2}),
		func(s *Spec) { s.Plan.Concurrency = 12 })
	const want = 18 * 200 << 10
	seen := map[int64]int{}
	last := 0
	testutil.Eventually(t, 30*time.Second, "the end", func() bool {
		if live, ok := f.s.Live()[st.ID]; ok && live.SizesKnown && live.Bytes > 0 {
			seen[live.TotalBytes]++
			if live.Pct < last {
				t.Errorf("%d%% after %d%%", live.Pct, last)
			}
			last = live.Pct
		}
		return f.get(st.ID).EndedAt != nil
	})
	for total := range seen {
		// A file's bytes are read a moment after the sum of them.
		if math.Abs(float64(total-want)) > 100<<10 {
			t.Errorf("a total of %d, want %d: %v", total, want, seen)
		}
	}
	if got := f.get(st.ID); got.Stats.Transfers != 18 || got.Stats.Bytes != want || got.Stats.TotalBytes != want {
		t.Errorf("%+v", got.Stats)
	}
}

// A limit on what a transfer may move or delete is for all of its folders together.
func TestLimitsAreForAllFolders(t *testing.T) {
	f := newFixture(t)
	p := foldersOf(t, operations.OpMove, 4, 5, 10<<10, operations.Options{"max_transfer": "60K", "transfers": 1, "cutoff_mode": "soft"})
	p.Concurrency = 1
	st := f.plan(p, moving)
	if got := f.wait(st.ID); got.State != StateFailed || got.Stats.Bytes < 60<<10 || got.Stats.Bytes > 80<<10 {
		t.Errorf("%s %+v", got.State, got.Stats)
	}
}

// An error in one folder is counted, its file is listed and offered again, the files of the other
// folders are moved, and what wasn't moved is still there.
func TestOneFoldersErrorIsKept(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads every file")
	}
	f := newFixture(t)
	p := foldersOf(t, operations.OpMove, 3, 4, 1<<10, nil)
	bad := filepath.Join(p.Steps[1].Src, "2")
	if err := os.Chmod(bad, 0); err != nil {
		t.Fatal(err)
	}
	st := f.plan(p, moving)
	got := f.wait(st.ID)
	if got.State != StateFailed || got.Stats.Errors != 1 || got.Stats.Transfers != 11 {
		t.Fatalf("%s %+v", got.State, got.Stats)
	}
	if _, err := os.Stat(bad); err != nil {
		t.Error(err)
	}
	failed, err := f.s.Files(f.ctx, st.ID, FilesQuery{Outcome: OutcomeFailed})
	if err != nil || len(failed.Items) != 1 || failed.Items[0].Name != "2" || failed.Items[0].Step == nil || *failed.Items[0].Step != 1 {
		t.Fatalf("%+v %v", failed.Items, err)
	}
	again, err := f.s.Retryable(f.ctx, st.ID)
	if err != nil || len(again.Items) != 1 || again.Items[0].Kind != "file" || again.Items[0].Label != "2" {
		t.Fatalf("%+v %v", again, err)
	}
	for _, g := range groups(t) {
		if strings.Contains(g, st.ID) {
			t.Errorf("group %s is left", g)
		}
	}
}

// A folder's group keeps as many finished files as the transfer's, so that none is missed between
// two ticks.
func TestManySmallFilesAreAllRecorded(t *testing.T) {
	f := newFixture(t)
	st := f.plan(foldersOf(t, operations.OpMove, 2, 220, 1, nil), moving)
	if got := f.wait(st.ID); got.State != StateCompleted || got.Stats.Transfers != 440 {
		t.Fatalf("%s %+v", got.State, got.Stats)
	}
	page, err := f.s.Files(f.ctx, st.ID, FilesQuery{Outcome: OutcomeTransferred})
	if err != nil || page.Total != 440 {
		t.Errorf("%d rows, %v", page.Total, err)
	}
}

// Ended folders share one allowance of finished files, and their last speed no longer counts.
func TestEndedFoldersLetGo(t *testing.T) {
	f := newFixture(t)
	st := f.plan(foldersOf(t, operations.OpMove, 3, 700, 1, nil), moving)
	f.wait(st.ID)
	var most float64
	for _, ev := range f.published(bus.TransfersProgress) {
		if p, ok := ev.Data.(bus.TransfersProgressData).Items[st.ID]; ok && len(p.Transferring) == 0 {
			most = max(most, p.Speed)
		}
	}
	if most != 0 {
		t.Errorf("%v bytes a second with nothing in transfer", most)
	}
}

// The folders that have ended keep no more finished files together than one group does.
func TestEndedFoldersShareTheCap(t *testing.T) {
	f := newFixture(t)
	st := f.plan(foldersOf(t, operations.OpMove, 4, 300, 1, nil), moving)
	f.s.mu.Lock()
	rn := f.s.running[st.ID]
	f.s.mu.Unlock()
	if rn == nil {
		t.Skip("it ended first")
	}
	testutil.Eventually(t, 20*time.Second, "the folders' end", func() bool {
		steps := rn.rec.StepStats()
		return len(steps) == 4 && !slices.ContainsFunc(steps, func(s operations.StepStats) bool { return !s.Ended })
	})
	stats := rn.stats.(tally)
	// Only what the tick has recorded is let go of.
	stats.take()
	stats.SetMaxCompletedTransfers(40)
	stats.RemoveDoneTransfers()
	// rclone keeps as many more as a group may have in transfer.
	if n := len(stats.Transferred()); n > 40+5*16 {
		t.Errorf("%d finished files kept", n)
	}
}

// A reader that doesn't record the finished files, unlike the tick, doesn't let them be cut down.
func TestOnlyRecordedFilesAreCutDown(t *testing.T) {
	p := foldersOf(t, operations.OpMove, 2, 20, 1, nil)
	p.Concurrency = 2
	rec, board := operations.NewRecord(*p), operations.NewBoard(*p)
	rec.CountApart(100)
	board.KeepFolders()
	ctx := accounting.WithStatsGroup(context.Background(), "cut/down")
	if err := p.Run(ctx, "", rec, board); err != nil {
		t.Fatal(err)
	}
	defer rec.DropStats(context.Background())
	stats := tally{accounting.StatsGroup(ctx, "cut/down"), rec}
	all := len(stats.Transferred())
	stats.SetMaxCompletedTransfers(2)
	stats.RemoveDoneTransfers()
	if n := len(stats.Transferred()); n != all {
		t.Fatalf("%d of %d files are left before the tick has read them", n, all)
	}
	stats.take()
	stats.SetMaxCompletedTransfers(2)
	stats.RemoveDoneTransfers()
	if n := len(stats.Transferred()); n >= all {
		t.Errorf("%d of %d files are left", n, all)
	}
}
