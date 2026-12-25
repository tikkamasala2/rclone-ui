package transfers

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/rclone/rclone-ui/core/internal/testutil"
	"github.com/rclone/rclone-ui/core/operations"
)

// folderPlan copies a folder with the named files, slowly enough that some of them wait.
func folderPlan(t *testing.T, names ...string) (*operations.Plan, string, string) {
	t.Helper()
	src, dst := filepath.ToSlash(t.TempDir()), filepath.ToSlash(t.TempDir())+"/to"
	for _, name := range names {
		writeFile(t, filepath.Join(src, name), 100<<10)
	}
	// A clone of a local file would pass the bandwidth limit, and nothing would ever wait.
	p := planOf(operations.Step{Op: operations.OpCopy, Src: src, Dst: ":local,no_clone=true:" + dst})
	return p, src, dst
}

func (f *fixture) pending(id string) []PendingItem {
	return f.s.Pending(PendingQuery{Transfer: id}).Items
}

func (f *fixture) listed(id string, waiting int) {
	f.t.Helper()
	defer func() {
		if f.t.Failed() {
			f.t.Logf("%+v %+v", f.pending(id), f.get(id))
		}
	}()
	testutil.Eventually(f.t, 10*time.Second, "the files listed", func() bool {
		n := 0
		for _, it := range f.pending(id) {
			if !it.Folder {
				n++
			}
		}
		return n == waiting
	})
}

// held starts a copy of a folder with every file held.
func (f *fixture) held(p *operations.Plan, names ...string) Started {
	f.t.Helper()
	f.pause(true)
	st := f.plan(p)
	// A paused transfer lists nothing, so the whole of it is held before the pause ends.
	f.changed(Changed{Changed: 1})(f.s.Hold([]ItemRef{{st.ID, ""}}, true))
	f.pause(false)
	return st
}

func TestSplitFilesAreItems(t *testing.T) {
	f := newFixture(t)
	f.s.SetLimit(1)
	p, _, dst := folderPlan(t, "a", "b", "sub/c", "d")
	p.Config = operations.Options{"bwlimit_file": "50K", "transfers": "1"}
	p.Steps[0].CreateEmptySrcDirs = true
	st := f.plan(p)
	// "a" runs, and three wait.
	f.listed(st.ID, 4)
	ids := map[string]PendingItem{}
	for _, it := range f.pending(st.ID) {
		ids[it.Item] = it
	}
	c := ids["0/sub/c"]
	if c.Name != "c" || !c.Movable || c.Size != 100<<10 || c.Destination != ":local,no_clone=true:"+dst+"/sub/c" || c.State != operations.ItemWaiting {
		t.Fatalf("%+v", ids)
	}
	f.changed(Changed{Changed: 1})(f.s.Skip(f.ctx, []ItemRef{{st.ID, "0/b"}}))
	f.changed(Changed{Changed: 1})(f.s.Hold([]ItemRef{{st.ID, "0/d"}}, true))
	f.changed(Changed{Changed: 1})(f.s.Prioritize([]ItemRef{{st.ID, "0/sub/c"}}, MoveTop))
	// The folder is no longer one thing that can be held or removed.
	f.changed(Changed{Gone: 1})(f.s.Hold([]ItemRef{{st.ID, "0"}}, true))
	f.changed(Changed{Changed: 1})(f.s.StartItems([]ItemRef{{st.ID, "0/sub/c"}}))
	// With only the held file left, the slot is given back to another transfer.
	other, _ := f.quick()
	if got := f.wait(other.ID).State; got != StateCompleted {
		t.Fatal(got)
	}
	f.state(st.ID, StateRunning)
	f.changed(Changed{Changed: 1})(f.s.Hold([]ItemRef{{st.ID, "0/d"}}, false))
	tr := f.wait(st.ID)
	if tr.State != StateCompleted || tr.Skipped != 1 {
		t.Fatalf("%s, %d removed: %s", tr.State, tr.Skipped, tr.Error)
	}
	for name, want := range map[string]bool{"a": true, "b": false, "sub/c": true, "d": true} {
		if _, err := os.Stat(filepath.Join(dst, name)); (err == nil) != want {
			t.Errorf("%s: %v", name, err)
		}
	}
	h, err := f.s.History(f.ctx, HistoryQuery{})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, it := range h.Items {
		if it.Transfer == st.ID {
			names = append(names, it.Name)
		}
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"a", "c", "d"}) {
		t.Errorf("history %q", names)
	}
	f.slotsGivenBack()
}

func TestSplitFailedFileIsRetried(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a file that can't be read")
	}
	f := newFixture(t)
	p, src, dst := folderPlan(t, "a", "locked", "z")
	if err := os.Chmod(filepath.Join(src, "locked"), 0); err != nil {
		t.Fatal(err)
	}
	st := f.plan(p)
	tr := f.wait(st.ID)
	if tr.State != StateFailed {
		t.Fatal(tr.State)
	}
	files, err := f.s.Files(f.ctx, st.ID, FilesQuery{Outcome: OutcomeFailed})
	if err != nil || len(files.Items) != 1 || files.Items[0].Name != "locked" {
		t.Fatalf("%+v %v", files, err)
	}
	r, err := f.s.Retryable(f.ctx, st.ID)
	if err != nil || len(r.Items) != 1 || r.Items[0].Kind != "file" || r.Items[0].Label != "locked" {
		t.Fatalf("%+v %v", r, err)
	}
	if err := os.Chmod(filepath.Join(src, "locked"), 0o600); err != nil {
		t.Fatal(err)
	}
	again, err := f.s.Retry(f.ctx, st.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := f.wait(again.ID); got.State != StateCompleted {
		t.Fatal(got.State, got.Error)
	}
	if _, err := os.Stat(filepath.Join(dst, "locked")); err != nil {
		t.Error(err)
	}
}

// What was removed from a running folder stays out when the update's resume runs the folder again.
func TestSplitResumeLeavesOutRemovedFiles(t *testing.T) {
	f := newFixture(t)
	p, _, dst := folderPlan(t, "a", "b", "c")
	st := f.held(p)
	// Nothing is listed while the whole transfer is held, so only the folder is an item.
	f.changed(Changed{Changed: 1})(f.s.Hold([]ItemRef{{st.ID, ""}}, false))
	f.wait(st.ID)
	if err := os.RemoveAll(dst); err != nil {
		t.Fatal(err)
	}

	p, _, dst = folderPlan(t, "a", "b", "c", "d")
	p.Config = operations.Options{"bwlimit_file": "50K", "transfers": "1"}
	st = f.plan(p)
	f.listed(st.ID, 4)
	f.changed(Changed{Changed: 2})(f.s.Skip(f.ctx, []ItemRef{{st.ID, "0/b"}, {st.ID, "0/c"}}))
	f.s.Shutdown(f.ctx, true)
	next := New(Options{DB: f.db, Bus: f.bus, Notifier: f.notes, Run: f.s.run})
	t.Cleanup(func() { next.Shutdown(context.Background(), false) })
	if err := next.Recover(f.ctx, 0); err != nil {
		t.Fatal(err)
	}
	testutil.Eventually(t, 30*time.Second, "the rest copied", func() bool {
		active, _ := next.Active(f.ctx)
		return len(active) == 0
	})
	for name, want := range map[string]bool{"a": true, "b": false, "c": false, "d": true} {
		if _, err := os.Stat(filepath.Join(dst, name)); (err == nil) != want {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestSplitStopWhileListing(t *testing.T) {
	f := newFixture(t)
	names := make([]string, 6000)
	for i := range names {
		names[i] = strconv.Itoa(i)
	}
	p, _, _ := folderPlan(t, names...)
	p.Config = operations.Options{"bwlimit_file": "10K", "transfers": "2"}
	f.s.SetLimit(1)
	st := f.plan(p)
	testutil.Eventually(t, 30*time.Second, "some listed", func() bool { return f.s.Queue().Waiting > 100 })
	began := time.Now()
	f.stop(st.ID)
	if tr := f.wait(st.ID); tr.State != StateStopped || time.Since(began) > 5*time.Second {
		t.Fatal(tr.State, time.Since(began))
	}
	f.slotsGivenBack()
}

func TestRetryPlanOfASplitFolder(t *testing.T) {
	step := operations.Step{Op: operations.OpCopy, Src: "/data/a/", Dst: "/backup/a", Except: []string{"old"}}
	src := retrySource{
		plan:   operations.Plan{V: 1, Steps: []operations.Step{step}},
		out:    &outcome{V: 1, Errors: []string{"disk full"}, Except: map[int][]string{0: {"old", "removed"}}},
		failed: []failedFile{failedTransfer("late.txt", "/data/a", "/backup/a", 0)},
	}
	if items := retryPlan(src); len(items) != 1 || items[0].Kind != "file" {
		t.Fatalf("%+v", items)
	}
	// A folder that didn't get through its files is retried as a whole, without the removed ones.
	src.out.Partial = []int{0}
	items := retryPlan(src)
	if len(items) != 1 || items[0].Kind != "step" || !slices.Equal(items[0].step.Except, []string{"old", "removed"}) {
		t.Fatalf("%+v", items)
	}
	left := resumeOf(src.plan, mustJSON(t, src.out))
	if len(left.Steps) != 1 || !slices.Equal(left.Steps[0].Except, []string{"old", "removed"}) {
		t.Errorf("%+v", left.Steps)
	}
}

// Pause, undo and the progress of a split folder, between its files.
func TestSplitPauseAndUndo(t *testing.T) {
	f := newFixture(t)
	p, _, dst := folderPlan(t, "a", "b", "c", "d")
	p.Config = operations.Options{"bwlimit_file": "50K", "transfers": "1"}
	st := f.plan(p)
	f.listed(st.ID, 4)
	group := func() PendingGroup { return f.s.Pending(PendingQuery{}).Groups[0] }
	if g := group(); !g.Pausable || g.RunningFolder || g.WholeHeld || g.Waiting != 3 || g.Running != 1 {
		t.Fatalf("%+v", g)
	}
	order := func() []string {
		var ids []string
		for _, r := range f.s.PendingRefs(PendingQuery{}).Refs {
			ids = append(ids, r.Item)
		}
		return ids
	}
	before := order()
	gone := []ItemRef{{st.ID, before[2]}}
	f.changed(Changed{Changed: 1})(f.s.Skip(f.ctx, gone))
	f.changed(Changed{Changed: 1})(f.s.Unskip(gone))
	if got := order(); !slices.Equal(got, before) {
		t.Fatal(got, before)
	}
	f.changed(Changed{Changed: 1})(f.s.Hold([]ItemRef{{st.ID, ""}}, true))
	if g := group(); g.Pausable || !g.WholeHeld || g.Held != 3 {
		t.Fatalf("%+v", g)
	}
	if q := f.s.Queue(); len(q.Unpausable) != 0 {
		t.Fatalf("%+v", q.Unpausable)
	}
	f.changed(Changed{Changed: 1})(f.s.Hold([]ItemRef{{st.ID, ""}}, false))
	f.pause(true)
	if q := f.s.Queue(); len(q.Unpausable) != 0 {
		t.Fatalf("%+v", q.Unpausable)
	}
	f.pause(false)
	if tr := f.wait(st.ID); tr.State != StateCompleted || tr.Skipped != 0 {
		t.Fatal(tr.State, tr.Skipped)
	}
	for _, name := range []string{"a", "b", "c", "d"} {
		if _, err := os.Stat(filepath.Join(dst, name)); err != nil {
			t.Error(err)
		}
	}
	f.slotsGivenBack()
}

// With the setting off, a new transfer's folder is one item.
func TestSplitSettingOff(t *testing.T) {
	f := newFixture(t)
	f.s.SetQueueFiles(false)
	p, _, dst := folderPlan(t, "a", "b")
	p.Config = operations.Options{"bwlimit_file": "100K", "transfers": "1"}
	st := f.plan(p)
	f.running(st.ID)
	// The setting is for new transfers.
	f.s.SetQueueFiles(true)
	if items := f.pending(st.ID); len(items) != 1 || !items[0].Folder {
		t.Fatalf("%+v", items)
	}
	f.changed(Changed{Gone: 1})(f.s.Hold([]ItemRef{{st.ID, ""}}, true))
	if tr := f.wait(st.ID); tr.State != StateCompleted {
		t.Fatal(tr.State)
	}
	if _, err := os.Stat(filepath.Join(dst, "b")); err != nil {
		t.Fatal(err)
	}
}

// The History of a split copy says what CopyDir's does: the copied files, the checked ones and the
// same numbers. A retry after a failure copies only what failed.
func TestSplitHistoryMatchesWhole(t *testing.T) {
	type recorded struct {
		copied, checked []string
		transfers       int64
		checks, errors  int64
		bytes           int64
		history         []string
	}
	var got [2]recorded
	for k, split := range []bool{false, true} {
		f := newFixture(t)
		f.s.SetQueueFiles(split)
		src, dst := filepath.ToSlash(t.TempDir()), filepath.ToSlash(t.TempDir())
		for _, name := range []string{"new", "sub/new", "same", "sub/same", "changed"} {
			writeFile(t, filepath.Join(src, name), 100)
		}
		for _, name := range []string{"same", "sub/same"} {
			writeFile(t, filepath.Join(dst, name), 100)
			info, err := os.Stat(filepath.Join(src, name))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(filepath.Join(dst, name), info.ModTime(), info.ModTime()); err != nil {
				t.Fatal(err)
			}
		}
		writeFile(t, filepath.Join(dst, "changed"), 5)
		st := f.plan(planOf(operations.Step{Op: operations.OpCopy, Src: src, Dst: dst}))
		tr := f.wait(st.ID)
		if tr.State != StateCompleted || tr.Stats == nil {
			t.Fatal(tr.State, tr.Error)
		}
		names := func(o Outcome) []string {
			page, err := f.s.Files(f.ctx, st.ID, FilesQuery{Outcome: o})
			if err != nil {
				t.Fatal(err)
			}
			var out []string
			for _, file := range page.Items {
				out = append(out, file.Name)
			}
			slices.Sort(out)
			return out
		}
		r := recorded{
			copied: names(OutcomeTransferred), checked: names(OutcomeChecked),
			transfers: tr.Stats.Transfers, checks: tr.Stats.Checks, errors: tr.Stats.Errors, bytes: tr.Stats.Bytes,
		}
		h, err := f.s.History(f.ctx, HistoryQuery{})
		if err != nil {
			t.Fatal(err)
		}
		for _, it := range h.Items {
			r.history = append(r.history, fmt.Sprintf("%s %s %s %d", it.Action, it.Name, it.State, *it.Size))
		}
		slices.Sort(r.history)
		got[k] = r
	}
	if !reflect.DeepEqual(got[0], got[1]) {
		t.Errorf("whole %+v\nsplit %+v", got[0], got[1])
	}
}
