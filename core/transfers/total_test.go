package transfers

import (
	"fmt"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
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

// Folders that wait for their turn are part of the total before they start. It is right from when
// it is known to the end, and what isn't there, what is left out and what is paused doesn't disturb it.
func TestWaitingFoldersAreInTheTotal(t *testing.T) {
	f := newFixture(t)
	p := foldersOf(t, operations.OpMove, 6, 3, 100<<10, operations.Options{"bwlimit_file": "200K", "transfers": 3})
	p.Concurrency = 2
	p.Steps[5].Except = []string{"0"}
	p.Filter = operations.Options{"exclude": []string{"1"}}
	st := f.plan(p, moving)
	const want = (6*2 - 1) * 100 << 10
	known, last, waited := 0, 0, false
	testutil.Eventually(t, 30*time.Second, "the end", func() bool {
		if live, ok := f.s.Live()[st.ID]; ok && live.SizesKnown {
			known++
			waited = waited || live.Waiting > 0
			if math.Abs(float64(live.TotalBytes-want)) > want/50 || live.Pct < last {
				t.Errorf("%d%% after %d%%, of %d bytes, want %d", live.Pct, last, live.TotalBytes, want)
			}
			last = live.Pct
		} else if known > 0 && ok {
			t.Errorf("no total after it was known: %+v", live)
		}
		return f.get(st.ID).EndedAt != nil
	})
	if known < 3 || !waited {
		t.Errorf("known %d times, while some waited: %v", known, waited)
	}
}

// Only a folder that waits is listed ahead: one that starts at once costs no listing more.
func TestOnlyWaitingFoldersAreListedAhead(t *testing.T) {
	var base int64
	// With a limit that is for the whole transfer no total is ever known, so nothing is listed for one.
	for _, c := range []struct {
		slots, more int
		limit       operations.Options
	}{{3, 0, nil}, {1, 2, nil}, {1, 0, operations.Options{"max_transfer": "1G"}}} {
		f := newFixture(t)
		p := foldersOf(t, operations.OpMove, 3, 2, 60<<10, operations.Options{"bwlimit_file": "60K", "transfers": 2})
		p.Concurrency = c.slots
		maps.Copy(p.Config, c.limit)
		var srcs []*counted
		for i := range p.Steps {
			c, name := newCounted(t, p.Steps[i].Src)
			srcs, p.Steps[i].Src = append(srcs, c), name
		}
		st := f.plan(p, moving)
		if got := f.wait(st.ID); got.State != StateCompleted {
			t.Fatalf("%s %s", got.State, got.Error)
		}
		var n int64
		for _, src := range srcs {
			n += src.lists.Load()
		}
		// Removing the source at the end of a move lists it too.
		if c.slots == 3 {
			base = n
		} else if n != base+int64(c.more) {
			t.Errorf("%d listings, want %d more than the %d without waiting: %v", n, c.more, base, c.limit)
		}
	}
}

// Files that are at the destination already are part of a waiting folder's size, and leave the total
// once rclone has compared them. The rest of the sum stays right.
func TestFilesAtTheDestinationLeaveTheTotal(t *testing.T) {
	f := newFixture(t)
	p := foldersOf(t, operations.OpMove, 2, 4, 200<<10, operations.Options{"bwlimit_file": "50K", "transfers": 4, "size_only": true})
	dst := t.TempDir()
	writeFile(t, filepath.Join(dst, "0"), 200<<10)
	p.Concurrency = 1
	_, p.Steps[1].Dst = newCounted(t, dst)
	st := f.plan(p, moving)
	var totals []int64
	testutil.Eventually(t, 30*time.Second, "the end", func() bool {
		if live, ok := f.s.Live()[st.ID]; ok && live.SizesKnown {
			if n := live.TotalBytes / (200 << 10); len(totals) == 0 || totals[len(totals)-1] != n {
				totals = append(totals, n)
			}
		}
		return f.get(st.ID).EndedAt != nil
	})
	got := f.get(st.ID)
	if fmt.Sprint(totals) != "[8 7]" || got.State != StateCompleted || got.Stats.Bytes != 1400<<10 || got.Stats.TotalBytes != 1400<<10 {
		t.Errorf("totals %v, %s %+v", totals, got.State, got.Stats)
	}
}

// A folder whose size is known from a listing ahead gives the total, but rclone's count of its files
// still grows, so none is given until rclone has found them all.
func TestNoFileCountOfAFolderBeingRead(t *testing.T) {
	f := newFixture(t)
	p := foldersOf(t, operations.OpMove, 2, 20, 20<<10, operations.Options{"bwlimit_file": "100K", "transfers": 1, "max_backlog": 5})
	p.Concurrency = 1
	st := f.plan(p, moving)
	testutil.Eventually(t, 60*time.Second, "the end", func() bool {
		if live, ok := f.s.Live()[st.ID]; ok && live.TotalFiles != 0 && live.TotalFiles != 40 {
			t.Errorf("%d of %d files, want of 40 or none", live.Files, live.TotalFiles)
		}
		return f.get(st.ID).EndedAt != nil
	})
}

// A completed transfer's total is what it came to, also when the last tick still had the listed size
// of a folder whose files were all at the destination.
func TestCompletedTotalLeavesOutWhatWasThere(t *testing.T) {
	f := newFixture(t)
	p := foldersOf(t, operations.OpMove, 2, 5, 100<<10, operations.Options{"bwlimit_file": "30K", "transfers": 5, "size_only": true})
	dst := t.TempDir()
	for i := range 5 {
		writeFile(t, filepath.Join(dst, strconv.Itoa(i)), 100<<10)
	}
	p.Concurrency = 1
	// Not a local folder, to which a move is taken for a rename and nothing is listed ahead.
	_, p.Steps[1].Dst = newCounted(t, dst)
	st := f.plan(p, moving)
	if got := f.wait(st.ID); got.State != StateCompleted || got.Stats.Bytes != 500<<10 || got.Stats.TotalBytes != 500<<10 {
		t.Errorf("%s %+v", got.State, got.Stats)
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
