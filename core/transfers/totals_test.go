package transfers

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rclone/rclone/fs/accounting"

	"github.com/rclone/rclone-ui/core/bus"
	"github.com/rclone/rclone-ui/core/internal/testutil"
	"github.com/rclone/rclone-ui/core/operations"
)

// moveOf moves n folders of three files each into memory. A moved folder runs whole.
func moveOf(t *testing.T, n, size int, limit string, name func(folder, file int) string) *operations.Plan {
	t.Helper()
	p, dst := planOf(), memory()
	for d := range n {
		src := t.TempDir()
		for i := range 3 {
			writeFile(t, filepath.Join(src, name(d, i)), size)
		}
		p.Steps = append(p.Steps, operations.Step{Op: operations.OpMove, Src: src, Dst: fmt.Sprintf("%s/%d", dst, d)})
	}
	p.Config = operations.Options{"bwlimit_file": limit, "transfers": 2}
	p.Concurrency = n
	return p
}

func distinct(folder, file int) string { return fmt.Sprintf("%d-%d", folder, file) }

func moving(s *Spec) { s.Form.Operation = operations.OperationMove }

// unread keeps rclone from going through a folder before it has moved most of it.
func unread(p *operations.Plan) *operations.Plan {
	p.Config["max_backlog"] = 0
	return p
}

// What rclone has found so far of a folder is no total, and no share of one shows.
func TestMovedFoldersHaveNoTotal(t *testing.T) {
	f := newFixture(t)
	st := f.plan(unread(moveOf(t, 3, 200<<10, "20K", distinct)), moving)
	var live bus.TransferProgress
	testutil.Eventually(t, 10*time.Second, "bytes", func() bool {
		live = f.s.Live()[st.ID]
		return live.Bytes > 0
	})
	if live.SizesKnown || live.TotalBytes != 0 || live.Pct != 0 || live.ETASeconds != nil || live.Items != 3 || live.ItemsDone != 0 {
		t.Errorf("%+v", live)
	}
	f.stop(st.ID)
	if got := f.wait(st.ID); got.State != StateStopped || got.Stats == nil || got.Stats.TotalBytes != 0 || got.Stats.Bytes == 0 {
		t.Errorf("%s %+v", got.State, got.Stats)
	}
}

// A single folder has rclone's own total, which counts the files that it has queued.
func TestOneMovedFolderHasATotal(t *testing.T) {
	f := newFixture(t)
	st := f.plan(moveOf(t, 1, 200<<10, "50K", distinct), moving)
	testutil.Eventually(t, 10*time.Second, "the total", func() bool {
		live := f.s.Live()[st.ID]
		return live.SizesKnown && live.TotalBytes == 600<<10 && live.Pct > 0
	})
	f.stop(st.ID)
	if got := f.wait(st.ID); got.Stats == nil || got.Stats.TotalBytes != 600<<10 {
		t.Errorf("%+v", got.Stats)
	}
}

// A download whose server doesn't say its size has no share either.
func TestAFileWithoutASizeHasNoTotal(t *testing.T) {
	ctx := context.Background()
	stats := accounting.NewStats(ctx)
	tr := stats.NewTransferRemoteSize("page.html", -1, nil, nil)
	acc := tr.Account(ctx, io.NopCloser(strings.NewReader("some bytes")))
	defer func() {
		_ = acc.Close()
		tr.Done(ctx, nil)
	}()
	if _, err := io.CopyN(io.Discard, acc, 4); err != nil {
		t.Fatal(err)
	}
	plan := planOf(operations.Step{Op: operations.OpCopyURL, URL: "https://example.com/page.html", Dst: "/a", DstRemote: "page.html"})
	p := progressOf(1, stats, nil)
	ofBoard(&p, *plan, operations.NewBoard(*plan), false, stats)
	if p.SizesKnown || p.TotalBytes != 0 || p.Pct != 0 || p.Bytes != 4 {
		t.Errorf("%+v", p)
	}
}

// Held items are left to do, also when there is no total that would say so.
func TestHeldItemsKeepATransferFromFinishing(t *testing.T) {
	p := bus.TransferProgress{Bytes: 4, Held: 1, Transferring: []bus.TransferringFile{{Name: "a", Size: 4, Bytes: 4}}}
	markFinishing(&p, nil, 1000)
	if p.FinishingSince != 0 || p.Transferring[0].FinishingSince != 1000 {
		t.Errorf("%+v", p)
	}
}

// A move of several folders that is stopped keeps no total, also before the first tick, and when
// a tick lands after its steps have settled, which looks as if all were known.
func TestStopKeepsNoUnknownTotal(t *testing.T) {
	for name, late := range map[string]*bus.TransferProgress{
		"before a tick": nil,
		"a late tick":   {SizesKnown: true, TotalBytes: 1 << 30},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			st := f.plan(unread(moveOf(t, 3, 200<<10, "100K", distinct)), moving)
			f.s.mu.Lock()
			rn := f.s.running[st.ID]
			f.s.mu.Unlock()
			testutil.Eventually(t, 10*time.Second, "bytes", func() bool { return rn.stats.GetBytes() > 0 })
			f.s.mu.Lock()
			rn.live = late
			f.s.mu.Unlock()
			f.stop(st.ID)
			if got := f.wait(st.ID); got.State != StateStopped || got.Stats == nil || got.Stats.TotalBytes != 0 || got.Stats.Bytes == 0 {
				t.Errorf("%s %+v", got.State, got.Stats)
			}
		})
	}
}
