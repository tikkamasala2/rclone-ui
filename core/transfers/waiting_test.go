package transfers

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rclone/rclone/fs"
	"github.com/rclone/rclone/fs/cache"

	"github.com/rclone/rclone-ui/core/bus"
	"github.com/rclone/rclone-ui/core/internal/testutil"
	"github.com/rclone/rclone-ui/core/operations"
)

// counted is a local folder as a remote that counts its listings, and may refuse them.
type counted struct {
	fs.Fs
	name     string
	features *fs.Features
	lists    atomic.Int64
	refuse   atomic.Bool
}

var countedRemotes atomic.Int64

func newCounted(t *testing.T, dir string) (*counted, string) {
	t.Helper()
	inner, err := fs.NewFs(context.Background(), ":local,no_clone=true:"+filepath.ToSlash(dir))
	if err != nil {
		t.Fatal(err)
	}
	c := &counted{Fs: inner, name: fmt.Sprintf("counted%d", countedRemotes.Add(1))}
	features := *inner.Features()
	features.ListP, features.ListR, features.Copy, features.Move, features.DirMove = nil, nil, nil, nil, nil
	features.IsLocal = false
	c.features = &features
	cache.Put(c.name+":", c)
	return c, c.name + ":"
}

func (c *counted) Name() string           { return c.name }
func (c *counted) Root() string           { return "" }
func (c *counted) String() string         { return c.name }
func (c *counted) Features() *fs.Features { return c.features }

func (c *counted) List(ctx context.Context, dir string) (fs.DirEntries, error) {
	c.lists.Add(1)
	if c.refuse.Load() {
		return nil, errors.New("not now")
	}
	return c.Fs.List(ctx, dir)
}

// drop is a drop of n files of size bytes from one folder, slow enough that most of them wait.
func drop(t *testing.T, n, size int, refuse bool) (*counted, *operations.Plan, string) {
	t.Helper()
	src, dst := t.TempDir(), t.TempDir()
	for i := range n {
		writeFile(t, filepath.Join(src, fmt.Sprintf("%02d", i)), size)
	}
	c, remote := newCounted(t, src)
	c.refuse.Store(refuse)
	p := planOf()
	p.Config = operations.Options{"bwlimit_file": "200K"}
	p.Concurrency = 2
	for i := range n {
		name := fmt.Sprintf("%02d", i)
		p.Steps = append(p.Steps, operations.Step{Op: operations.OpCopyFile, Src: remote, SrcRemote: name, Dst: dst, DstRemote: name})
	}
	return c, p, dst
}

func (f *fixture) percentages(id string) (pct []int, shares []float64) {
	for _, ev := range f.published(bus.TransfersProgress) {
		if p, ok := ev.Data.(bus.TransfersProgressData).Items[id]; ok {
			pct = append(pct, p.Pct)
			if p.SizesKnown && p.TotalBytes > 0 {
				shares = append(shares, float64(p.Bytes)/float64(p.TotalBytes))
			}
		}
	}
	return pct, shares
}

func TestDroppedFilesGetSizesFromOneListing(t *testing.T) {
	f := newFixture(t)
	c, p, _ := drop(t, 60, 100<<10, false)
	st := f.plan(p)
	testutil.Eventually(t, 10*time.Second, "the sizes", func() bool {
		items := f.pending(st.ID)
		return len(items) > 2 && !slices.ContainsFunc(items, func(it PendingItem) bool {
			return it.State == operations.ItemWaiting && it.Size != 100<<10
		})
	})
	if n := c.lists.Load(); n != 1 {
		t.Fatalf("%d listings for the sizes, want 1", n)
	}
	if got := f.wait(st.ID).State; got != StateCompleted {
		t.Fatal(got)
	}
	if n := c.lists.Load(); n != 1 {
		t.Fatalf("%d listings in all, want 1", n)
	}
	pct, shares := f.percentages(st.ID)
	t.Log(pct)
	if len(pct) < 3 || !slices.IsSorted(pct) || !slices.IsSorted(shares) {
		t.Fatalf("the percentage ran backwards: %v %v", pct, shares)
	}
}

func TestSizesThatCannotBeReadOnlyStayUnknown(t *testing.T) {
	f := newFixture(t)
	c, p, _ := drop(t, 12, 100<<10, true)
	st := f.plan(p)
	testutil.Eventually(t, 10*time.Second, "the refused listing", func() bool { return c.lists.Load() == 1 })
	for _, it := range f.pending(st.ID) {
		if it.State == operations.ItemWaiting && it.Size != -1 {
			t.Fatalf("%+v", it)
		}
	}
	got := f.wait(st.ID)
	if got.State != StateCompleted || got.Error != "" || c.lists.Load() != 1 {
		t.Fatalf("%+v, %d listings", got, c.lists.Load())
	}
	if pct, _ := f.percentages(st.ID); !slices.IsSorted(pct) {
		t.Fatalf("the percentage ran backwards: %v", pct)
	}
}

func syncOfSixty(t *testing.T, config operations.Options) (*counted, *counted, *operations.Plan) {
	t.Helper()
	src, dst := t.TempDir(), t.TempDir()
	for i := range 60 {
		writeFile(t, filepath.Join(src, fmt.Sprintf("%02d", i)), 50<<10)
	}
	from, a := newCounted(t, src)
	to, b := newCounted(t, dst)
	p := syncOf(a, b)
	p.Config = operations.Options{"bwlimit_file": "100K", "transfers": "2"}
	for k, v := range config {
		p.Config[k] = v
	}
	return from, to, p
}

func (f *fixture) syncRows(id string) (rows []PendingItem, group PendingGroup, running int) {
	page := f.s.Pending(PendingQuery{Transfer: id})
	for _, it := range page.Items {
		if it.State == operations.ItemWaiting {
			rows = append(rows, it)
		}
	}
	if len(page.Groups) > 0 {
		group = page.Groups[0]
	}
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	if rn := f.s.running[id]; rn != nil && rn.live != nil {
		running = len(rn.live.Transferring)
	}
	return rows, group, running
}

func TestSyncListsItsWaitingFiles(t *testing.T) {
	f := newFixture(t)
	from, to, p := syncOfSixty(t, nil)
	st := f.plan(p)
	testutil.Eventually(t, 10*time.Second, "the waiting files", func() bool {
		rows, _, _ := f.syncRows(st.ID)
		return len(rows) >= 57 && len(rows) <= 58
	})
	// 60 files, two at a time: what waits is what hasn't been copied and doesn't run.
	for range 3 {
		page := f.s.Pending(PendingQuery{Transfer: st.ID})
		rows, group, _ := f.syncRows(st.ID)
		var done, active int
		f.s.mu.Lock()
		rn := f.s.running[st.ID]
		f.s.mu.Unlock()
		for _, snap := range rn.stats.Transferred() {
			if !snap.Checked {
				done++
			}
		}
		active = 2
		truth := 60 - done - active
		if diff := len(rows) - truth; diff < -1 || diff > 1 {
			t.Fatalf("%d waiting rows, %d in truth (%d done)", len(rows), truth, done)
		}
		if group.FilesWaiting != len(rows) || page.Total != len(rows)+1 {
			t.Fatalf("%+v %d %d", group, page.Total, len(rows))
		}
		last := rows[len(rows)-1]
		if last.Movable || last.Name != "59" || last.Size != 50<<10 || !strings.HasSuffix(last.Destination, "59") {
			t.Fatalf("%+v", last)
		}
		f.changed(Changed{Gone: 1})(f.s.Hold([]ItemRef{last.ItemRef}, true))
		time.Sleep(1100 * time.Millisecond)
	}
	if refs := f.s.PendingRefs(PendingQuery{Transfer: st.ID}); refs.Total != 1 {
		t.Fatalf("a sync's files can be selected: %+v", refs.Total)
	}
	if got := f.wait(st.ID).State; got != StateCompleted {
		t.Fatal(got)
	}
	if from.lists.Load() != 1 || to.lists.Load() != 1 {
		t.Fatalf("%d and %d listings, want one of each", from.lists.Load(), to.lists.Load())
	}
}

func TestSyncThatTracksRenamesOnlyCounts(t *testing.T) {
	f := newFixture(t)
	_, _, p := syncOfSixty(t, operations.Options{"track_renames": "true"})
	st := f.plan(p)
	testutil.Eventually(t, 10*time.Second, "the count", func() bool {
		rows, group, _ := f.syncRows(st.ID)
		return len(rows) == 0 && group.FilesWaiting > 40 && group.FilesWaiting <= 58
	})
	if err := f.s.Stop(f.ctx, st.ID); err != nil {
		t.Fatal(err)
	}
	f.wait(st.ID)
}
