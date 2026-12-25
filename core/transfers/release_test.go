package transfers

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/rclone/rclone-ui/core/internal/testutil"
	"github.com/rclone/rclone-ui/core/operations"
)

// Only "Resume all" releases what the user paused by hand: not the pause of the queue, not the
// banner of what came back, and not resuming a restored transfer.
func TestOnlyResumeAllReleasesHandPauses(t *testing.T) {
	f := newFixture(t)
	f.pause(true)
	p, dst := filePlan(t, "a", "b")
	for i := range p.Steps {
		p.Steps[i].Op = operations.OpMoveFile
	}
	one := f.plan(p, func(s *Spec) { s.Form = operations.Form{Operation: operations.OperationMove} })
	f.changed(Changed{Changed: 1})(f.s.Hold([]ItemRef{{one.ID, "0"}}, true))
	// Another one, paused whole by hand.
	q, qdst := filePlan(t, "c")
	whole := f.plan(q)
	f.changed(Changed{Changed: 1})(f.s.Hold([]ItemRef{{whole.ID, ""}}, true))
	f.s.Shutdown(f.ctx, false)
	f.restart()
	f.pause(false)
	if err := f.s.ResumeRestored(); err != nil {
		t.Fatal(err)
	}
	testutil.Eventually(t, 10*time.Second, "b moved", func() bool { return len(present(dst, "b")) == 1 })
	time.Sleep(1200 * time.Millisecond)
	if len(present(dst, "a")) != 0 || len(present(qdst, "c")) != 0 {
		t.Fatal("something paused by hand ran")
	}
	for _, g := range f.s.Pending(PendingQuery{}).Groups {
		if g.Restored {
			t.Errorf("still from last time: %+v", g)
		}
	}
	// Restored again with only hand pauses left: none of the two ways starts them.
	f.s.Shutdown(f.ctx, false)
	f.restart()
	if err := f.s.ResumeRestored(); err != nil {
		t.Fatal(err)
	}
	f.pause(true)
	f.pause(false)
	time.Sleep(1200 * time.Millisecond)
	if len(present(dst, "a")) != 0 || len(present(qdst, "c")) != 0 {
		t.Fatal("something paused by hand ran")
	}
	if st := f.s.Queue(); !st.Stalled || st.HeldByUser != 2 {
		t.Fatalf("%+v", st)
	}
	if err := f.s.ResumeAll(); err != nil {
		t.Fatal(err)
	}
	testutil.Eventually(t, 10*time.Second, "all of it", func() bool {
		return len(present(dst, "a", "b")) == 2 && len(present(qdst, "c")) == 1
	})
}

// Resuming a restored transfer itself keeps the pauses of single files.
func TestResumeARestoredTransferKeepsItsHeldFiles(t *testing.T) {
	f := newFixture(t)
	f.pause(true)
	p, dst := filePlan(t, "a")
	st := f.plan(p)
	f.changed(Changed{Changed: 1})(f.s.Hold([]ItemRef{{st.ID, "0"}}, true))
	f.s.Shutdown(f.ctx, false)
	f.restart()
	f.pause(false)
	f.changed(Changed{Changed: 1})(f.s.Hold([]ItemRef{{st.ID, ""}}, false))
	time.Sleep(1200 * time.Millisecond)
	if len(present(dst, "a")) != 0 {
		t.Fatal("the held file ran")
	}
}

// What was removed or done in a continuation isn't offered again by the row it came from.
func TestRetryFollowsTheChain(t *testing.T) {
	f := newFixture(t)
	f.pause(true)
	p, dst := filePlan(t, "a", "b", "c", "d")
	p.Concurrency = 2
	st := f.plan(p)
	// started marks a waiting transfer as one that had started, and restarts.
	started := func(id string) string {
		f.exec(`UPDATE transfers SET started_ms = 1, state = 'running' WHERE id = ?`, id)
		f.s.stopping.Store(true)
		f.restart()
		return f.openRows()[0].ID
	}
	second := started(st.ID)
	f.changed(Changed{Changed: 1})(f.s.Skip(f.ctx, []ItemRef{{second, "0"}}))
	third := started(second)
	f.changed(Changed{Changed: 1})(f.s.Skip(f.ctx, []ItemRef{{third, "0"}}))
	f.changed(Changed{Changed: 1})(f.s.Hold([]ItemRef{{third, ""}}, false))
	f.pause(false)
	f.wait(third)
	if got := present(dst, "a", "b", "c", "d"); !slices.Equal(got, []string{"c", "d"}) {
		t.Fatal(got)
	}
	for _, id := range []string{st.ID, second} {
		r, err := f.s.Retryable(f.ctx, id)
		if err != nil || len(r.Items) != 0 {
			t.Errorf("%s offers %+v %v", id, r.Items, err)
		}
		if started, err := f.s.Retry(f.ctx, id, nil); err == nil {
			t.Errorf("retried as %s", started.ID)
		}
	}
}

// A file that has moved is recorded at once, so that a kill doesn't bring it back.
func TestAFinishedMoveIsRecordedAtOnce(t *testing.T) {
	f := newFixture(t)
	src, dst := t.TempDir(), memory()
	writeFile(t, filepath.Join(src, "small"), 10)
	writeFile(t, filepath.Join(src, "big"), 1<<20)
	move := func(name string) operations.Step {
		return operations.Step{Op: operations.OpMoveFile, Src: src, SrcRemote: name, Dst: dst, DstRemote: name}
	}
	p := planOf(move("small"), move("big"))
	p.Config = operations.Options{"bwlimit_file": "10K", "transfers": "1"}
	p.Concurrency = 2
	st := f.plan(p, func(s *Spec) { s.Form = operations.Form{Operation: operations.OperationMove} })
	testutil.Eventually(t, 3*time.Second, "the small one recorded", func() bool {
		raw, ok, err := f.db.GetMeta(f.ctx, movingPrefix+st.ID+".0")
		_, gone := os.Stat(filepath.Join(src, "small"))
		return err == nil && ok && gone != nil && len(raw) > 0 && raw[len(raw)-len(`"done":true}`):] == `"done":true}`
	})
	// Killed before the next write of the board.
	f.s.stopping.Store(true)
	f.restart()
	g := f.s.Pending(PendingQuery{}).Groups
	if len(g) != 1 || g[0].Done != 1 || g[0].Total != 2 {
		t.Fatalf("%+v", g)
	}
}
