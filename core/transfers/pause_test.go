package transfers

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/rclone/rclone-ui/core/bus"
	"github.com/rclone/rclone-ui/core/internal/testutil"
	"github.com/rclone/rclone-ui/core/operations"
)

// filePlan copies one small file for each name, from a folder of their own to another.
func filePlan(t *testing.T, names ...string) (*operations.Plan, string) {
	t.Helper()
	src, dst := t.TempDir(), t.TempDir()
	p := planOf()
	for _, name := range names {
		writeFile(t, filepath.Join(src, name), 10)
		p.Steps = append(p.Steps, operations.Step{
			Op: operations.OpCopyFile, Src: src, SrcRemote: name, Dst: dst, DstRemote: name,
		})
	}
	return p, dst
}

func (f *fixture) plan(p *operations.Plan, spec ...func(*Spec)) Started {
	f.t.Helper()
	s := Spec{Origin: page, Form: operations.Form{Operation: operations.OperationCopy}, Plan: p, noWait: true}
	for _, fn := range spec {
		fn(&s)
	}
	st, err := f.s.Start(f.ctx, s)
	if err != nil {
		f.t.Fatal(err)
	}
	return st
}

func (f *fixture) pause(on bool) {
	f.t.Helper()
	if err := f.s.SetPaused(on); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) changed(want Changed) func(Changed, error) {
	return func(got Changed, err error) {
		f.t.Helper()
		if err != nil || got != want {
			f.t.Fatalf("changed %+v, %v, want %+v", got, err, want)
		}
	}
}

func (f *fixture) busy() int {
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	return f.s.queue.busy
}

func (f *fixture) slotsGivenBack() {
	f.t.Helper()
	f.settled()
	testutil.Eventually(f.t, 10*time.Second, "no slot taken", func() bool { return f.busy() == 0 })
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	if len(f.s.queue.waiting) != 0 || len(f.s.open) != 0 {
		f.t.Fatalf("waiting %d, open %d", len(f.s.queue.waiting), len(f.s.open))
	}
}

// idle starts a transfer of two files, "a" and "b", with b held, and returns once a is copied
// and the transfer has given its slot back.
func (f *fixture) idle() (Started, string) {
	f.t.Helper()
	p, dst := filePlan(f.t, "a", "b")
	f.pause(true)
	st := f.plan(p)
	f.changed(Changed{Changed: 1})(f.s.Hold([]ItemRef{{st.ID, "1"}}, true))
	f.pause(false)
	testutil.Eventually(f.t, 10*time.Second, "the transfer parked", func() bool {
		f.s.mu.Lock()
		defer f.s.mu.Unlock()
		rn := f.s.running[st.ID]
		return rn != nil && rn.parked
	})
	if _, err := os.Stat(filepath.Join(dst, "a")); err != nil {
		f.t.Fatal(err)
	}
	return st, dst
}

func TestIdleTransferGivesItsSlotBack(t *testing.T) {
	f := newFixture(t)
	f.s.SetLimit(1)
	a, dst := f.idle()
	b, _ := f.quick()
	if got := f.wait(b.ID).State; got != StateCompleted {
		t.Fatalf("b %s", got)
	}
	f.state(a.ID, StateRunning)
	f.changed(Changed{Changed: 1})(f.s.Hold([]ItemRef{{a.ID, "1"}}, false))
	if got := f.wait(a.ID).State; got != StateCompleted {
		t.Fatalf("a %s", got)
	}
	if _, err := os.Stat(filepath.Join(dst, "b")); err != nil {
		t.Fatal(err)
	}
	f.slotsGivenBack()
}

// An idle transfer that goes on takes a slot although there is none free.
func TestIdleTransferTakesASlotBeyondTheLimit(t *testing.T) {
	for name, resume := range map[string]func(f *fixture, id string){
		"resume": func(f *fixture, id string) { f.changed(Changed{Changed: 1})(f.s.Hold([]ItemRef{{id, "1"}}, false)) },
		"start":  func(f *fixture, id string) { f.changed(Changed{Changed: 1})(f.s.StartItems([]ItemRef{{id, "1"}})) },
		"whole":  func(f *fixture, id string) { f.changed(Changed{Changed: 1})(f.s.StartItems([]ItemRef{{id, ""}})) },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.s.SetLimit(1)
			a, _ := f.idle()
			b := f.slow()
			c, _ := f.quick()
			resume(f, a.ID)
			if got := f.wait(a.ID).State; got != StateCompleted {
				t.Fatalf("a %s", got)
			}
			// a gives its slot back after its end is said, and b still holds the only one.
			testutil.Eventually(t, 10*time.Second, "one slot taken", func() bool { return f.busy() == 1 })
			f.state(c.ID, StateQueued)
			f.state(b.ID, StateRunning)
			f.stop(b.ID)
			f.wait(c.ID)
			f.slotsGivenBack()
		})
	}
}

func TestStoppingAnIdleTransfer(t *testing.T) {
	for name, stop := range map[string]func(f *fixture, id string){
		"stop": (*fixture).stop,
		"stop all": func(f *fixture, _ string) {
			if _, err := f.s.StopAll(f.ctx); err != nil {
				f.t.Fatal(err)
			}
		},
		"remove the last": func(f *fixture, id string) { f.changed(Changed{Changed: 1})(f.s.Skip(f.ctx, []ItemRef{{id, "1"}})) },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.s.SetLimit(1)
			a, dst := f.idle()
			began := time.Now()
			stop(f, a.ID)
			tr := f.wait(a.ID)
			if time.Since(began) > time.Second {
				t.Errorf("took %v", time.Since(began))
			}
			want := StateStopped
			if name == "remove the last" {
				want = StateCompleted
				if tr.Skipped != 1 {
					t.Errorf("skipped %d", tr.Skipped)
				}
			}
			if tr.State != want {
				t.Fatalf("state %s", tr.State)
			}
			if _, err := os.Stat(filepath.Join(dst, "b")); err == nil {
				t.Error("b was copied")
			}
			f.slotsGivenBack()
		})
	}
}

func TestChangingTheLimitWhileIdle(t *testing.T) {
	f := newFixture(t)
	f.s.SetLimit(1)
	a, _ := f.idle()
	for _, n := range []int{0, 2, 1} {
		f.s.SetLimit(n)
	}
	b := f.slow()
	c, _ := f.quick()
	f.state(b.ID, StateRunning)
	f.state(c.ID, StateQueued)
	f.stop(b.ID)
	f.wait(c.ID)
	f.stop(a.ID)
	f.wait(a.ID)
	f.slotsGivenBack()
}

func TestShutdownWhileIdleOrPaused(t *testing.T) {
	f := newFixture(t)
	f.s.SetLimit(1)
	a, _ := f.idle()
	f.pause(true)
	b, _ := f.quick()
	began := time.Now()
	f.s.Shutdown(f.ctx, false)
	if took := time.Since(began); took > 2*time.Second {
		t.Errorf("took %v", took)
	}
	if tr := f.get(a.ID); tr.State != StateInterrupted || tr.EndedAt != nil {
		t.Errorf("%s ended %v", tr.State, tr.EndedAt)
	}
	// The one that never started stays as it was.
	if tr := f.get(b.ID); tr.State != StateQueued || tr.EndedAt != nil {
		t.Errorf("%s ended %v", tr.State, tr.EndedAt)
	}
	if err := f.s.SetPaused(false); !errors.Is(err, ErrShuttingDown) {
		t.Errorf("SetPaused = %v", err)
	}
}

func TestPausedQueue(t *testing.T) {
	f := newFixture(t)
	f.pause(true)
	waiting, _ := f.quick()
	f.state(waiting.ID, StateQueued)

	folder := filepath.Join(t.TempDir(), "gone")
	writeFile(t, filepath.Join(folder, "x"), 1)
	purge := f.plan(planOf(operations.Step{Op: operations.OpPurge, Src: filepath.Dir(folder), SrcRemote: "gone"}),
		func(s *Spec) { s.Form.Operation = operations.OperationDeleteFolder })
	if got := f.wait(purge.ID).State; got != StateCompleted {
		t.Fatalf("purge %s", got)
	}

	one, two := t.TempDir(), t.TempDir()
	writeFile(t, filepath.Join(one, "a"), 1)
	writeFile(t, filepath.Join(two, "b"), 1)
	_, err := f.s.Start(f.ctx, Spec{Origin: page, Form: operations.BisyncArgs{Source: one, Destination: two}.Form()})
	if err == nil || !operations.IsFirstRun(err.Error()) {
		t.Fatalf("Start = %v, want the first run's refusal", err)
	}
	f.s.SetLimit(0)
	f.s.SetLimit(3)
	f.state(waiting.ID, StateQueued)
	if q := f.s.Queue(); !q.Paused || q.Waiting != 1 || q.Transfers != 1 {
		t.Fatalf("queue %+v", q)
	}
	f.pause(false)
	if got := f.wait(waiting.ID).State; got != StateCompleted {
		t.Fatalf("state %s", got)
	}
	f.slotsGivenBack()
}

func TestStopAllKeepsThePause(t *testing.T) {
	f := newFixture(t)
	f.s.SetLimit(1)
	a, _ := f.idle()
	f.pause(true)
	b, _ := f.quick()
	if n, err := f.s.StopAll(f.ctx); err != nil || n != 2 {
		t.Fatalf("stopped %d, %v", n, err)
	}
	for _, st := range []Started{a, b} {
		if got := f.wait(st.ID).State; got != StateStopped {
			t.Errorf("state %s", got)
		}
	}
	if !f.s.Queue().Paused {
		t.Error("the pause ended")
	}
	f.slotsGivenBack()
}

func TestPauseAgainstStart(t *testing.T) {
	f := newFixture(t)
	for range 5 {
		var wg sync.WaitGroup
		for range 6 {
			p, _ := filePlan(t, "a")
			wg.Go(func() { f.plan(p) })
		}
		wg.Go(func() { f.pause(true) })
		wg.Wait()
		f.s.mu.Lock()
		for id, p := range f.s.open {
			// Either its item was taken before the pause, or it waits.
			if c := p.board.Counts(); c.Waiting > 0 && !p.board.Idle() {
				t.Errorf("%s may still start: %+v", id, c)
			}
		}
		f.s.mu.Unlock()
		f.pause(false)
		testutil.Eventually(t, 10*time.Second, "all ended", func() bool { q := f.s.Queue(); return q.Transfers == 0 })
	}
	f.slotsGivenBack()
}

func TestRemovingItems(t *testing.T) {
	f := newFixture(t)
	f.pause(true)
	p, dst := filePlan(t, "a", "b", "c")
	some := f.plan(p)
	p2, _ := filePlan(t, "d")
	all := f.plan(p2)
	f.changed(Changed{Changed: 1, Gone: 2})(f.s.Skip(f.ctx, []ItemRef{{some.ID, "1"}, {some.ID, "9"}, {"nope", "0"}}))
	f.changed(Changed{Changed: 1})(f.s.Skip(f.ctx, []ItemRef{{all.ID, "0"}}))
	if tr := f.wait(all.ID); tr.State != StateStopped || tr.StartedAt != nil || tr.Skipped != 1 {
		t.Fatalf("all removed: %s %v %d", tr.State, tr.StartedAt, tr.Skipped)
	}
	f.pause(false)
	if tr := f.wait(some.ID); tr.State != StateCompleted || tr.Skipped != 1 || tr.Error != "" {
		t.Fatalf("some removed: %s %d %q", tr.State, tr.Skipped, tr.Error)
	}
	if _, err := os.Stat(filepath.Join(dst, "b")); err == nil {
		t.Error("b was copied")
	}
	f.slotsGivenBack()
}

// A resume after an update leaves out what was removed from a transfer that never ran.
func TestResumeLeavesOutRemovedItems(t *testing.T) {
	f := newFixture(t)
	f.pause(true)
	p, dst := filePlan(t, "a", "b")
	st := f.plan(p)
	f.changed(Changed{Changed: 1})(f.s.Skip(f.ctx, []ItemRef{{st.ID, "0"}}))
	f.s.Shutdown(f.ctx, true)
	next := New(Options{DB: f.db, Bus: f.bus, Notifier: f.notes, Run: f.s.run})
	t.Cleanup(func() { next.Shutdown(context.Background(), false) })
	if err := next.Recover(f.ctx, 0); err != nil {
		t.Fatal(err)
	}
	// The pause came along.
	if q := next.Queue(); !q.Paused || q.Waiting != 1 {
		t.Fatalf("%+v", q)
	}
	if err := next.SetPaused(false); err != nil {
		t.Fatal(err)
	}
	testutil.Eventually(t, 10*time.Second, "b copied", func() bool {
		_, err := os.Stat(filepath.Join(dst, "b"))
		active, _ := next.Active(f.ctx)
		return err == nil && len(active) == 0
	})
	if _, err := os.Stat(filepath.Join(dst, "a")); err == nil {
		t.Error("a was copied")
	}
}

func TestHoldAWaitingTransfer(t *testing.T) {
	f := newFixture(t)
	f.s.SetLimit(1)
	first := f.slow()
	held, _ := f.quick()
	next, _ := f.quick()
	whole := []ItemRef{{held.ID, ""}}
	f.changed(Changed{Changed: 1})(f.s.Hold(whole, true))
	f.stop(first.ID)
	if got := f.wait(next.ID).State; got != StateCompleted {
		t.Fatalf("next %s", got)
	}
	f.state(held.ID, StateQueued)
	if g := f.s.Pending(PendingQuery{}).Groups; len(g) != 1 || !g[0].WholeHeld || g[0].QueuePosition != 1 || g[0].Held != 1 {
		t.Fatalf("groups %+v", g)
	}
	f.changed(Changed{Changed: 1})(f.s.Hold(whole, false))
	f.wait(held.ID)
	f.slotsGivenBack()
}

// A sync can be held whole while it waits, although its order can't change.
func TestHoldAWaitingSync(t *testing.T) {
	f := newFixture(t)
	f.pause(true)
	src, dst := t.TempDir(), t.TempDir()
	writeFile(t, filepath.Join(src, "a"), 1)
	st := f.plan(planOf(operations.Step{Op: operations.OpSync, Src: src, Dst: dst}),
		func(s *Spec) { s.Form.Operation = operations.OperationSync })
	f.changed(Changed{Changed: 1})(f.s.Hold([]ItemRef{{st.ID, ""}}, true))
	f.pause(false)
	f.state(st.ID, StateQueued)
	if err := f.s.StartNow(st.ID); err != nil {
		t.Fatal(err)
	}
	if got := f.wait(st.ID).State; got != StateCompleted {
		t.Fatalf("state %s", got)
	}
	f.slotsGivenBack()
}

func TestDirectActionsCannotBeHeld(t *testing.T) {
	f := newFixture(t)
	f.s.SetLimit(1)
	first := f.slow()
	f.pause(true)
	purge := f.plan(planOf(operations.Step{Op: operations.OpPurge, Src: t.TempDir(), SrcRemote: "x"}),
		func(s *Spec) { s.Form.Operation = operations.OperationPurge })
	f.changed(Changed{Gone: 1})(f.s.Hold([]ItemRef{{purge.ID, ""}}, true))
	f.changed(Changed{Gone: 1})(f.s.Hold([]ItemRef{{purge.ID, "0"}}, true))
	f.stop(first.ID)
	f.wait(purge.ID)
	f.slotsGivenBack()
}

func TestStartWhilePaused(t *testing.T) {
	f := newFixture(t)
	f.s.SetLimit(1)
	f.pause(true)
	p, dst := filePlan(t, "a", "b")
	one := f.plan(p)
	whole, _ := f.quick()
	f.changed(Changed{Changed: 1})(f.s.StartItems([]ItemRef{{one.ID, "1"}}))
	testutil.Eventually(t, 10*time.Second, "b copied", func() bool {
		_, err := os.Stat(filepath.Join(dst, "b"))
		return err == nil
	})
	if err := f.s.StartNow(whole.ID); err != nil {
		t.Fatal(err)
	}
	if got := f.wait(whole.ID).State; got != StateCompleted {
		t.Fatalf("whole %s", got)
	}
	if _, err := os.Stat(filepath.Join(dst, "a")); err == nil {
		t.Error("a started while paused")
	}
	f.pause(false)
	f.wait(one.ID)
	f.slotsGivenBack()
}

func TestPrioritize(t *testing.T) {
	f := newFixture(t)
	f.pause(true)
	f.s.SetLimit(1)
	var ids []string
	for range 3 {
		p, _ := filePlan(t, "a", "b", "c")
		ids = append(ids, f.plan(p).ID)
	}
	order := func() []string {
		var out []string
		for _, it := range f.s.Pending(PendingQuery{}).Items {
			out = append(out, fmt.Sprintf("%d%s", slices.Index(ids, it.Transfer), it.Name))
		}
		return out
	}
	// The first one was admitted nowhere, so all three wait.
	f.changed(Changed{Changed: 1})(f.s.Prioritize([]ItemRef{{ids[2], "2"}}, MoveTop))
	want := []string{"2c", "2a", "2b", "0a", "0b", "0c", "1a", "1b", "1c"}
	if got := order(); !slices.Equal(got, want) {
		t.Fatalf("top: %v", got)
	}
	f.changed(Changed{Changed: 2})(f.s.Prioritize([]ItemRef{{ids[0], ""}, {ids[1], ""}}, MoveTop))
	f.changed(Changed{Changed: 1})(f.s.Prioritize([]ItemRef{{ids[0], ""}}, MoveDown))
	want = []string{"1a", "1b", "1c", "0a", "0b", "0c", "2c", "2a", "2b"}
	if got := order(); !slices.Equal(got, want) {
		t.Fatalf("whole: %v", got)
	}
	if _, err := f.s.Prioritize(nil, "sideways"); err == nil {
		t.Error("took an unknown move")
	}
	if _, err := f.s.Hold(make([]ItemRef, maxRefs+1), true); err == nil {
		t.Error("took too many refs")
	}
}

func TestPendingPages(t *testing.T) {
	f := newFixture(t)
	f.pause(true)
	names := map[string]bool{}
	for _, n := range []int{150, 9_850} {
		p := planOf()
		for i := range n {
			p.Steps = append(p.Steps, operations.Step{Op: operations.OpCopyFile, Src: "/nope", SrcRemote: strconv.Itoa(i), Dst: "/nope2", DstRemote: strconv.Itoa(i)})
		}
		f.plan(p)
	}
	for offset := 0; ; {
		page := f.s.Pending(PendingQuery{Offset: offset, Limit: 1000})
		if page.Total != 10_000 || len(page.Groups) != 2 || len(page.Items) > maxPage {
			t.Fatalf("total %d, groups %d, items %d", page.Total, len(page.Groups), len(page.Items))
		}
		if len(page.Items) == 0 {
			break
		}
		for _, it := range page.Items {
			k := it.Transfer + "/" + it.Item
			if names[k] {
				t.Fatalf("%s twice", k)
			}
			names[k] = true
		}
		offset += len(page.Items)
	}
	if len(names) != 10_000 {
		t.Fatalf("%d items", len(names))
	}
	if got := f.s.Pending(PendingQuery{Search: "9849"}).Total; got != 1 {
		t.Errorf("search found %d", got)
	}
}

// 1,000 quick files, then a slow one, which keeps the transfer running over a few ticks.
func TestPendingIsPublishedOncePerTick(t *testing.T) {
	f := newFixture(t)
	names := make([]string, 1000)
	for i := range names {
		names[i] = strconv.Itoa(i)
	}
	p, _ := filePlan(t, append(names, "slow")...)
	writeFile(t, filepath.Join(p.Steps[0].Src, "slow"), 2<<20)
	p.Steps[len(names)].Dst = memory()
	p.Config = operations.Options{"bwlimit_file": "10K"}
	began := time.Now()
	st := f.plan(p)
	testutil.Eventually(t, 30*time.Second, "three ticks", func() bool { return time.Since(began) > 3*tickEvery })
	got, most := len(f.published(bus.TransfersPending)), int(time.Since(began)/tickEvery)+1
	if got == 0 || got > most {
		t.Errorf("published %d times in %v", got, time.Since(began))
	}
	f.stop(st.ID)
	f.wait(st.ID)
}

func TestTotalsOfTwoFolders(t *testing.T) {
	f := newFixture(t)
	p := planOf()
	dst := memory()
	for range 2 {
		src := t.TempDir()
		for i := range 6 {
			writeFile(t, filepath.Join(src, strconv.Itoa(i)), 8<<10)
		}
		p.Steps = append(p.Steps, operations.Step{Op: operations.OpCopy, Src: src, Dst: dst + "/" + filepath.Base(src)})
	}
	p.Config = operations.Options{"bwlimit_file": "4K", "transfers": 2}
	p.Concurrency = 2
	// Concurrency 2 of 2 folders: both run at once.
	st := f.plan(p)
	var last int64
	seen := 0
	testutil.Eventually(t, 30*time.Second, "the transfer ended", func() bool {
		if live, ok := f.s.Live()[st.ID]; ok {
			seen++
			// A folder is one item until its files are listed, and then they are.
			if live.TotalFiles < last || live.TotalFiles > 12 || live.SizesKnown && live.TotalFiles != 12 {
				t.Errorf("total files %d after %d, sizes known %v", live.TotalFiles, last, live.SizesKnown)
			}
			last = live.TotalFiles
		}
		return f.get(st.ID).EndedAt != nil
	})
	if seen == 0 || last != 12 {
		t.Fatalf("progress seen %d times, %d files", seen, last)
	}
}

func TestStartNowWhileAnotherIsIdle(t *testing.T) {
	f := newFixture(t)
	f.s.SetLimit(1)
	a, _ := f.idle()
	b := f.slow()
	c, _ := f.quick()
	f.state(c.ID, StateQueued)
	if err := f.s.StartNow(c.ID); err != nil {
		t.Fatal(err)
	}
	f.wait(c.ID)
	testutil.Eventually(t, 10*time.Second, "one slot taken", func() bool { return f.busy() == 1 })
	f.stop(b.ID)
	f.wait(b.ID)
	f.stop(a.ID)
	f.wait(a.ID)
	f.slotsGivenBack()
}
