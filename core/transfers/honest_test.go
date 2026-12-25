package transfers

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rclone/rclone-ui/core/internal/testutil"
	"github.com/rclone/rclone-ui/core/operations"
)

// slowFolder starts the copy of a folder that takes minutes, and returns once it runs.
func (f *fixture) slowFolder() Started {
	f.t.Helper()
	src := filepath.Join(f.t.TempDir(), "trip")
	writeFile(f.t, filepath.Join(src, "a"), 2<<20)
	// A moved folder runs whole, and so does a copied one with the setting off.
	p := planOf(operations.Step{Op: operations.OpMove, Src: src, Dst: memory()})
	p.Config = operations.Options{"bwlimit_file": "10K"}
	st := f.plan(p)
	f.running(st.ID)
	return st
}

func (f *fixture) running(id string) {
	f.t.Helper()
	testutil.Eventually(f.t, 10*time.Second, "an item runs", func() bool {
		return f.s.Queue().Running > 0
	})
}

func TestPauseOfARunningFolderSaysItCannot(t *testing.T) {
	f := newFixture(t)
	st := f.slowFolder()
	f.changed(Changed{Gone: 1})(f.s.Hold([]ItemRef{{st.ID, ""}}, true))
	if g := f.s.Pending(PendingQuery{}).Groups[0]; g.WholeHeld {
		t.Fatalf("shown as held: %+v", g)
	}
	f.pause(true)
	q := f.s.Queue()
	if len(q.Unpausable) != 1 || q.Unpausable[0].ID != st.ID {
		t.Fatalf("unpausable %+v", q.Unpausable)
	}
	testutil.Eventually(t, 10*time.Second, "progress", func() bool {
		f.s.mu.Lock()
		defer f.s.mu.Unlock()
		rn := f.s.running[st.ID]
		return rn != nil && rn.live != nil && !rn.live.Paused
	})
	f.stop(st.ID)
	f.wait(st.ID)
	f.slotsGivenBack()
}

// A pause holds what waits beside a running folder, and says that the folder goes on. Once
// nothing waits, it says that there is nothing to pause.
func TestPauseBesideARunningFolder(t *testing.T) {
	f := newFixture(t)
	src, one := filepath.Join(t.TempDir(), "trip"), t.TempDir()
	writeFile(t, filepath.Join(src, "a"), 2<<20)
	writeFile(t, filepath.Join(one, "b"), 10)
	p := planOf(operations.Step{Op: operations.OpCopy, Src: src, Dst: memory()},
		operations.Step{Op: operations.OpCopyFile, Src: one, SrcRemote: "b", Dst: memory(), DstRemote: "b"})
	// Two slots and three items: two folders run, and the file waits.
	p.Config, p.Concurrency = operations.Options{"bwlimit_file": "10K"}, 2
	p.Steps = []operations.Step{p.Steps[0], p.Steps[0], p.Steps[1]}
	st := f.plan(p)
	f.running(st.ID)
	group := func() PendingGroup { return f.s.Pending(PendingQuery{}).Groups[0] }
	if g := group(); !g.Pausable || !g.RunningFolder || g.Waiting != 1 {
		t.Fatalf("%+v", g)
	}
	f.changed(Changed{Changed: 1})(f.s.Hold([]ItemRef{{st.ID, ""}}, true))
	if g := group(); g.Pausable || !g.WholeHeld || g.Held != 1 || !g.RunningFolder {
		t.Fatalf("%+v", g)
	}
	// Nothing is left that a pause could hold.
	f.changed(Changed{Gone: 1})(f.s.Hold([]ItemRef{{st.ID, ""}}, true))
	// Without the held item, no hold is left.
	f.changed(Changed{Changed: 1})(f.s.Skip(f.ctx, []ItemRef{{st.ID, "2"}}))
	if g := group(); g.Pausable || g.WholeHeld {
		t.Fatalf("%+v", g)
	}
	f.stop(st.ID)
	f.wait(st.ID)
	f.slotsGivenBack()
}

func TestUndoingARemoval(t *testing.T) {
	f := newFixture(t)
	f.s.SetLimit(1)
	a, _ := f.idle()
	p, _ := filePlan(t, "c")
	first := f.slow()
	gone := f.plan(p)
	f.changed(Changed{Changed: 1, Gone: 1})(f.s.Skip(f.ctx, []ItemRef{{a.ID, "0"}, {gone.ID, "0"}}))
	// "a" was copied, so nothing of it was removed; the waiting transfer ends with its item.
	f.changed(Changed{Gone: 1})(f.s.Unskip([]ItemRef{{gone.ID, "0"}}))
	f.wait(gone.ID)
	f.stop(first.ID)
	f.stop(a.ID)
	f.wait(a.ID)
	f.slotsGivenBack()
}

func TestAnUndoneRemovalRuns(t *testing.T) {
	f := newFixture(t)
	f.pause(true)
	p, dst := filePlan(t, "a", "b")
	st := f.plan(p)
	refs := []ItemRef{{st.ID, "1"}}
	f.changed(Changed{Changed: 1})(f.s.Skip(f.ctx, refs))
	f.changed(Changed{Changed: 1})(f.s.Unskip(refs))
	f.pause(false)
	if tr := f.wait(st.ID); tr.State != StateCompleted || tr.Skipped != 0 {
		t.Fatalf("%s %d", tr.State, tr.Skipped)
	}
	if _, err := os.Stat(filepath.Join(dst, "b")); err != nil {
		t.Fatal(err)
	}
	f.changed(Changed{Gone: 1})(f.s.Unskip(refs))
	f.slotsGivenBack()
}

func TestPendingRefsAreAllOfThem(t *testing.T) {
	f := newFixture(t)
	f.pause(true)
	names := make([]string, maxPage+50)
	for i := range names {
		names[i] = fmt.Sprintf("f%03d", i)
	}
	p, _ := filePlan(t, names...)
	st := f.plan(p)
	f.changed(Changed{Changed: 1})(f.s.Hold([]ItemRef{{st.ID, "249"}}, true))
	all := f.s.PendingRefs(PendingQuery{})
	if all.Total != len(names) || len(all.Refs) != len(names) {
		t.Fatal(all.Total, len(all.Refs))
	}
	if last := all.Refs[249]; last.State != operations.ItemHeld || !last.Movable {
		t.Fatalf("%+v", last)
	}
	if found := f.s.PendingRefs(PendingQuery{Search: "f00"}); found.Total != 10 {
		t.Fatal(found.Total)
	}
	f.stop(st.ID)
	f.wait(st.ID)
}
