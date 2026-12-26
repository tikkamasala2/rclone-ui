package transfers

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/rclone/rclone-ui/core/bus"
	"github.com/rclone/rclone-ui/core/internal/testutil"
	"github.com/rclone/rclone-ui/core/operations"
	"github.com/rclone/rclone-ui/core/rclone"
)

// Folders that are moved whole have a true total once rclone has gone through them: it is what
// they hold from then on to the end, and so is the share.
func TestMovedFoldersHaveATrueTotal(t *testing.T) { trueTotal(t, operations.OpMove) }

// So do copied folders, with their files kept out of the queue.
func TestCopiedFoldersHaveATrueTotal(t *testing.T) { trueTotal(t, operations.OpCopy) }

func trueTotal(t *testing.T, op string) {
	f := newFixture(t)
	f.s.SetQueueFiles(false)
	st := f.plan(foldersOf(t, op, 4, 6, 200<<10, operations.Options{"bwlimit_file": "100K", "transfers": 2}), moving)
	const want = 24 * 200 << 10
	known, last := 0, 0
	testutil.Eventually(t, 30*time.Second, "the end", func() bool {
		if live, ok := f.s.Live()[st.ID]; ok && live.SizesKnown {
			known++
			if math.Abs(float64(live.TotalBytes-want)) > want/100 || live.Pct < last || live.TotalFiles != 24 {
				t.Errorf("%d%% after %d%%, of %d bytes, want %d: %+v", live.Pct, last, live.TotalBytes, want, live)
			}
			if share := int(live.Bytes * 100 / want); live.FinishingSince == 0 && (live.Pct < share-1 || live.Pct > share+1) {
				t.Errorf("%d%%, want %d%%", live.Pct, share)
			}
			last = live.Pct
		}
		return f.get(st.ID).EndedAt != nil
	})
	if known < 3 || last < 60 {
		t.Errorf("known %d times, up to %d%%", known, last)
	}
}

// Nothing of a folder's total is given before rclone has gone through it.
func TestNoTotalWhileAFolderIsRead(t *testing.T) {
	f := newFixture(t)
	p := foldersOf(t, operations.OpMove, 2, 30, 20<<10, operations.Options{"bwlimit_file": "20K", "transfers": 1, "max_backlog": 5})
	st := f.plan(p, moving)
	early := 0
	testutil.Eventually(t, 60*time.Second, "a known total", func() bool {
		live := f.s.Live()[st.ID]
		if !live.SizesKnown && live.Bytes > 0 {
			early++
		}
		if live.SizesKnown && math.Abs(float64(live.TotalBytes-60*20<<10)) > 40<<10 {
			t.Errorf("%+v", live)
		}
		return live.SizesKnown
	})
	if early == 0 {
		t.Error("the total was known at once")
	}
	f.stop(st.ID)
	if got := f.wait(st.ID); got.Stats.TotalBytes < 58*20<<10 {
		t.Errorf("%+v", got.Stats)
	}
}

// With a limit that is for the whole transfer, the folders count together, and no total is known.
func TestNoTotalWithASharedLimit(t *testing.T) {
	f := newFixture(t)
	st := f.plan(foldersOf(t, operations.OpMove, 2, 2, 100<<10, operations.Options{"bwlimit_file": "50K", "transfers": 2, "max_transfer": "1G"}), moving)
	testutil.Eventually(t, 10*time.Second, "bytes", func() bool { return f.s.Live()[st.ID].Bytes > 0 })
	if live := f.s.Live()[st.ID]; live.SizesKnown || live.Pct != 0 {
		t.Errorf("%+v", live)
	}
	f.stop(st.ID)
	f.wait(st.ID)
}

// rclone stops listing while 10,000 files wait, so of a larger folder it has found all only near the
// end. Until then there is no total and no share, also not in History.
func TestNoTotalOfALargeFolderUntilItIsFound(t *testing.T) {
	f := newFixture(t)
	p := foldersOf(t, operations.OpMove, 2, 1, 1, operations.Options{"bwlimit_file": "10K", "transfers": 1})
	// Sparse files, too large to move in this test's time.
	for i := range 10500 {
		path := filepath.Join(p.Steps[0].Src, fmt.Sprintf("more%05d", i))
		writeFile(t, path, 0)
		if err := os.Truncate(path, 1<<20); err != nil {
			t.Fatal(err)
		}
	}
	st := f.plan(p, moving)
	f.s.mu.Lock()
	rn := f.s.running[st.ID]
	f.s.mu.Unlock()
	testutil.Eventually(t, 30*time.Second, "a full queue", func() bool {
		return slices.ContainsFunc(rn.rec.StepStats(), func(s operations.StepStats) bool {
			return s.Step == 0 && rclone.StatsOf(s, true).TotalTransfers >= 10000
		})
	})
	// A tick or two.
	seen := len(f.published(bus.TransfersProgress))
	testutil.Eventually(t, 10*time.Second, "two ticks", func() bool { return len(f.published(bus.TransfersProgress)) >= seen+2 })
	if live := f.s.Live()[st.ID]; rn.rec.Found(0) || live.SizesKnown || live.Pct != 0 || live.TotalBytes != 0 || live.TotalFiles != 0 {
		t.Errorf("%+v", live)
	}
	f.stop(st.ID)
	if got := f.wait(st.ID); got.Stats.TotalBytes != 0 {
		t.Errorf("%+v", got.Stats)
	}
}
