package transfers

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rclone/rclone-ui/core/internal/testutil"
	"github.com/rclone/rclone-ui/core/operations"
)

const notFound = "The source can't be found"

// A folder move that comes back and finds its source gone, as with a drive that was unplugged,
// is never said to be done.
func TestMoveWithoutItsSourceFails(t *testing.T) {
	f := newFixture(t)
	base := filepath.ToSlash(t.TempDir())
	for _, name := range []string{"a", "b", "c"} {
		writeFile(t, base+"/drive/photos/"+name, 100<<10)
	}
	p := planOf(operations.Step{Op: operations.OpMove, Src: base + "/drive/photos", Dst: memory()})
	p.Config = operations.Options{"bwlimit_file": "50K", "transfers": "1"}
	st := f.plan(p, func(s *Spec) { s.Form = operations.Form{Operation: operations.OperationMove} })
	testutil.Eventually(t, 20*time.Second, "one file moved", func() bool {
		return len(present(base+"/drive/photos", "a", "b", "c")) == 2
	})
	f.s.Shutdown(f.ctx, false)
	if err := os.Rename(base+"/drive", base+"/elsewhere"); err != nil {
		t.Fatal(err)
	}
	f.restart()
	id := f.openRows()[0].ID
	f.changed(Changed{Changed: 1})(f.s.Hold([]ItemRef{{id, ""}}, false))
	tr := f.wait(id)
	if tr.State != StateFailed || !strings.Contains(tr.Error, "1 of 1") {
		t.Fatalf("%s %q", tr.State, tr.Error)
	}
	r, err := f.s.Retryable(f.ctx, st.ID)
	if err != nil {
		t.Fatal(err)
	}
	r, err = f.s.Retryable(f.ctx, id)
	if err != nil || len(r.Items) != 1 || !strings.Contains(r.Items[0].Error, notFound) {
		t.Fatalf("%+v %v", r, err)
	}
}

// olderBuild does to the ledger what the start of every build without a kept queue does.
func (f *fixture) olderBuild() {
	f.t.Helper()
	f.exec(`UPDATE transfers SET state = 'interrupted' WHERE state IN ('queued','running')`)
	f.exec(`UPDATE transfers SET ended_ms = MAX(created_ms, 1) WHERE ended_ms IS NULL`)
	f.exec(`UPDATE transfers SET resume = 0 WHERE resume = 1`)
	f.exec(`DELETE FROM meta WHERE key = ?`, resumeOrderKey)
}

// What an older build has interrupted stays ended: after an update, a quit or a kill.
func TestAfterAnOlderBuild(t *testing.T) {
	for _, how := range []string{"update", "quit", "kill"} {
		f := newFixture(t)
		p, _, dst := folderPlan(t, "a", "b", "c")
		p.Config = operations.Options{"bwlimit_file": "50K", "transfers": "1"}
		f.s.SetLimit(1)
		ran := f.plan(p)
		f.listed(ran.ID, 3)
		f.changed(Changed{Changed: 1})(f.s.Hold([]ItemRef{{ran.ID, "0/b"}}, true))
		q, qdst := filePlan(t, "x", "y")
		waited := f.plan(q)
		f.changed(Changed{Changed: 1})(f.s.Hold([]ItemRef{{waited.ID, "1"}}, true))
		switch how {
		case "kill":
			held := f.s
			held.stopping.Store(true)
		default:
			f.s.Shutdown(f.ctx, how == "update")
		}
		before := len(present(dst, "a", "b", "c"))
		f.olderBuild()
		f.restart()
		time.Sleep(1200 * time.Millisecond)
		open := f.openRows()
		// The one that never ran was left open by a quit or an update, and the older build ended
		// it. The one that ran was left open too.
		if len(open) != 0 {
			t.Errorf("%s: came back: %+v", how, open)
		}
		if got := len(present(dst, "a", "b", "c")); got != before || len(present(qdst, "x", "y")) != 0 {
			t.Errorf("%s: something was copied", how)
		}
		for _, id := range []string{ran.ID, waited.ID} {
			if tr := f.get(id); tr.State != StateInterrupted || tr.EndedAt == nil {
				t.Errorf("%s: %s %v", how, tr.State, tr.EndedAt)
			}
		}
	}
}

// A change that can't be written says so, and is written when it can be.
func TestUnsavedChangesAreSaidAndRetried(t *testing.T) {
	f := newFixture(t)
	f.pause(true)
	p, _ := filePlan(t, "a", "b", "c")
	st := f.plan(p)
	f.exec(`CREATE TRIGGER full BEFORE INSERT ON meta BEGIN SELECT RAISE(FAIL, 'disk full'); END`)
	for name, change := range map[string]func() (Changed, error){
		"remove":  func() (Changed, error) { return f.s.Skip(f.ctx, []ItemRef{{st.ID, "0"}}) },
		"pause":   func() (Changed, error) { return f.s.Hold([]ItemRef{{st.ID, "1"}}, true) },
		"reorder": func() (Changed, error) { return f.s.Prioritize([]ItemRef{{st.ID, "2"}}, MoveTop) },
	} {
		if got, err := change(); err != nil || !got.Unsaved {
			t.Errorf("%s: %+v %v", name, got, err)
		}
	}
	if err := f.s.SetPaused(false); err == nil {
		t.Error("the pause was said to be kept")
	}
	if !f.s.Queue().Unsaved {
		t.Fatal("the queue doesn't say that it isn't saved")
	}
	f.exec(`DROP TRIGGER full`)
	testutil.Eventually(t, 20*time.Second, "saved", func() bool { return !f.s.Queue().Unsaved })
	raw, ok, err := f.db.GetMeta(f.ctx, boardKeyPrefix+st.ID)
	if err != nil || !ok || !strings.Contains(raw, `"skipped":["0"]`) {
		t.Errorf("%q %v", raw, err)
	}
	if v, _, _ := f.db.GetMeta(f.ctx, pausedKey); v != "0" {
		t.Errorf("paused %q", v)
	}
}

// A retry of the interrupted row of a transfer that came back would do it twice.
func TestNoRetryOfWhatCameBack(t *testing.T) {
	f := newFixture(t)
	p, _, _ := folderPlan(t, "a", "b", "c")
	p.Config = operations.Options{"bwlimit_file": "50K", "transfers": "1"}
	st := f.plan(p)
	f.listed(st.ID, 3)
	for range 2 {
		f.s.Shutdown(f.ctx, false)
		f.restart()
		open := f.openRows()
		f.changed(Changed{Changed: 1})(f.s.Hold([]ItemRef{{open[0].ID, ""}}, false))
		f.listed(open[0].ID, 3)
	}
	open := f.openRows()
	if len(open) != 1 {
		t.Fatalf("%+v", open)
	}
	r, err := f.s.Retryable(f.ctx, st.ID)
	if err != nil || len(r.Items) != 0 || r.Continued == nil || r.Continued.ID != open[0].ID {
		t.Fatalf("%+v %v", r, err)
	}
	if started, err := f.s.Retry(f.ctx, st.ID, nil); err == nil {
		t.Fatalf("retried as %s", started.ID)
	}
	if rows := f.openRows(); !slices.EqualFunc(rows, open, func(a, b Transfer) bool { return a.ID == b.ID }) {
		t.Fatalf("%+v", rows)
	}
	if d, err := f.s.Get(f.ctx, st.ID); err != nil || d.Retryable != 0 || d.Continued == nil {
		t.Errorf("%+v %v", d, err)
	}
	f.stop(open[0].ID)
}

// A file that had moved when the drive was unplugged is proven to have moved by a retry, once the
// drive is back.
func TestRetryProvesWhatHadMoved(t *testing.T) {
	f := newFixture(t)
	f.pause(true)
	p, dst := filePlan(t, "a", "b")
	for i := range p.Steps {
		p.Steps[i].Op = operations.OpMoveFile
	}
	src := p.Steps[0].Src
	st := f.plan(p, func(s *Spec) { s.Form = operations.Form{Operation: operations.OperationMove} })
	info, err := os.Stat(filepath.Join(src, "a"))
	if err != nil {
		t.Fatal(err)
	}
	f.exec(`UPDATE transfers SET started_ms = 1, state = 'running' WHERE id = ?`, st.ID)
	f.exec(`INSERT INTO meta (key, value, updated_at) VALUES (?, ?, 0)`, movingPrefix+st.ID+".0",
		string(mustJSON(t, operations.Seen{Size: info.Size(), Mod: info.ModTime()})))
	if err := os.Rename(filepath.Join(src, "a"), filepath.Join(dst, "a")); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(src, src+".away"); err != nil {
		t.Fatal(err)
	}
	f.s.stopping.Store(true)
	f.restart()
	f.pause(false)
	id := f.openRows()[0].ID
	f.changed(Changed{Changed: 1})(f.s.Hold([]ItemRef{{id, ""}}, false))
	if tr := f.wait(id); tr.State != StateFailed {
		t.Fatal(tr.State)
	}
	if err := os.Rename(src+".away", src); err != nil {
		t.Fatal(err)
	}
	// Also after another restart.
	f.s.Shutdown(f.ctx, false)
	f.restart()
	again, err := f.s.Retry(f.ctx, id, nil)
	if err != nil {
		t.Fatal(err)
	}
	if tr := f.wait(again.ID); tr.State != StateCompleted || len(present(dst, "a", "b")) != 2 {
		t.Fatal(tr.State, tr.Error, present(dst, "a", "b"))
	}
}
