package transfers

import (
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
	p := planOf(operations.Step{Op: operations.OpCopy, Src: src, Dst: memory()})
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
