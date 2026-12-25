package transfers

import (
	"bufio"
	"context"
	"encoding/csv"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rclone/rclone-ui/core/internal/testutil"
	"github.com/rclone/rclone-ui/core/operations"
)

// restart is the next start of the app over the same database.
func (f *fixture) restart(tweak ...func(*Service)) *Service {
	f.t.Helper()
	next := New(Options{DB: f.db, Bus: f.bus, Notifier: f.notes, Run: f.s.run})
	next.reported = f.s.reported
	f.t.Cleanup(func() { next.Shutdown(context.Background(), false) })
	for _, fn := range tweak {
		fn(next)
	}
	if err := next.Recover(f.ctx, 0); err != nil {
		f.t.Fatal(err)
	}
	f.s = next
	return next
}

func (f *fixture) openRows() []Transfer {
	f.t.Helper()
	active, err := f.s.Active(f.ctx)
	if err != nil {
		f.t.Fatal(err)
	}
	slices.SortFunc(active, func(a, b Transfer) int { return int(a.Seq - b.Seq) })
	return active
}

// states lists each pending item of a transfer and its state, in the order they run.
func (f *fixture) states(id string) []string {
	f.t.Helper()
	var out []string
	for _, it := range f.pending(id) {
		out = append(out, it.Item+" "+string(it.State))
	}
	return out
}

// threeFiles starts a copy of three files that waits behind a slow one: "1" is held, "2" goes
// first, and "0" follows.
func (f *fixture) threeFiles() (slow, waiting Started, dst string) {
	f.t.Helper()
	f.s.SetLimit(1)
	slow = f.slow()
	p, dst := filePlan(f.t, "a", "b", "c")
	waiting = f.plan(p)
	f.changed(Changed{Changed: 1})(f.s.Hold([]ItemRef{{waiting.ID, "1"}}, true))
	f.changed(Changed{Changed: 1})(f.s.Prioritize([]ItemRef{{waiting.ID, "2"}}, MoveTop))
	return slow, waiting, dst
}

func present(dir string, names ...string) []string {
	var out []string
	for _, name := range names {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			out = append(out, name)
		}
	}
	return out
}

// An update, and a logout with "resume" on: what was open goes on, and what the user held stays
// held. A transfer that never started keeps its row.
func TestKeepOverAnUpdate(t *testing.T) {
	f := newFixture(t)
	slow, waiting, dst := f.threeFiles()
	f.s.Shutdown(f.ctx, true)
	// An older build resumes what the column says, and knows nothing of holds.
	if tr := f.get(waiting.ID); tr.State != StateQueued || tr.EndedAt != nil || tr.Resume {
		t.Fatalf("%s %v %v", tr.State, tr.EndedAt, tr.Resume)
	}
	if tr := f.get(slow.ID); tr.State != StateInterrupted || !tr.Resume {
		t.Fatalf("%s %v", tr.State, tr.Resume)
	}
	f.restart(func(s *Service) { s.SetLimit(1) })
	open := f.openRows()
	if len(open) != 2 || open[0].ID != waiting.ID || open[1].RetryOf != slow.ID || open[1].State != StateRunning {
		t.Fatalf("%+v", open)
	}
	if got, want := f.states(waiting.ID), []string{"2 waiting", "0 waiting", "1 held"}; !slices.Equal(got, want) {
		t.Errorf("%v", got)
	}
	f.stop(open[1].ID)
	testutil.Eventually(t, 10*time.Second, "the others copied", func() bool {
		return len(present(dst, "a", "c")) == 2 && slices.Equal(f.states(waiting.ID), []string{"1 held"})
	})
	if got := present(dst, "b"); len(got) != 0 {
		t.Fatal("the held file was copied")
	}
}

// After a quit nothing starts until the user resumes, and resuming leaves the holds of single
// items. A transfer that never started keeps its row, also over five restarts.
func TestKeepOverAQuit(t *testing.T) {
	f := newFixture(t)
	slow, waiting, dst := f.threeFiles()
	for range 5 {
		f.s.Shutdown(f.ctx, false)
		f.restart()
	}
	var rows int
	if err := f.db.R.QueryRow(`SELECT COUNT(*) FROM transfers WHERE id = ? OR retry_of = ?`, waiting.ID, waiting.ID).Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("%d rows of the waiting one (%v)", rows, err)
	}
	open := f.openRows()
	if len(open) != 2 || open[0].ID != waiting.ID || open[1].RetryOf == "" || slow.ID == open[1].ID {
		t.Fatalf("%+v", open)
	}
	time.Sleep(1500 * time.Millisecond)
	if q := f.s.Queue(); q.Running != 0 || q.Waiting != 0 || q.Held != 4 {
		t.Fatalf("%+v", q)
	}
	if got := present(dst, "a", "b", "c"); len(got) != 0 {
		t.Fatal("copied", got)
	}
	groups := f.s.Pending(PendingQuery{}).Groups
	if len(groups) != 2 || !groups[0].Restored || !groups[0].WholeHeld || !groups[1].Restored {
		t.Fatalf("%+v", groups)
	}
	f.stop(open[1].ID)
	f.changed(Changed{Changed: 1})(f.s.Hold([]ItemRef{{waiting.ID, ""}}, false))
	testutil.Eventually(t, 10*time.Second, "the others copied", func() bool {
		return len(present(dst, "a", "c")) == 2 && slices.Equal(f.states(waiting.ID), []string{"1 held"})
	})
	if len(present(dst, "b")) != 0 {
		t.Fatal("the held file was copied")
	}
	// Restored again while it has started: a new row, still held.
	f.s.Shutdown(f.ctx, true)
	f.restart()
	open = f.openRows()
	if len(open) != 1 || open[0].RetryOf != waiting.ID {
		t.Fatalf("%+v", open)
	}
	if got := f.states(open[0].ID); !slices.Equal(got, []string{"0 held"}) {
		t.Fatalf("%v", got)
	}
	f.changed(Changed{Changed: 1})(f.s.Hold([]ItemRef{{open[0].ID, "0"}}, false))
	f.wait(open[0].ID)
	if len(present(dst, "a", "b", "c")) != 3 {
		t.Fatal("not all copied")
	}
	var keys int
	if err := f.db.R.QueryRow(`SELECT COUNT(*) FROM meta WHERE key LIKE 'transfers.board.%'`).Scan(&keys); err != nil || keys != 0 {
		t.Errorf("%d keys left (%v)", keys, err)
	}
}

func TestKeepThePause(t *testing.T) {
	f := newFixture(t)
	f.pause(true)
	f.s.Shutdown(f.ctx, false)
	if !f.restart().Queue().Paused {
		t.Fatal("not paused")
	}
	f.pause(false)
	f.s.Shutdown(f.ctx, false)
	if f.restart().Queue().Paused {
		t.Fatal("paused")
	}
	// What can't be read is a pause.
	f.exec(`UPDATE meta SET value = '{' WHERE key = ?`, pausedKey)
	f.s.Shutdown(f.ctx, false)
	if !f.restart().Queue().Paused {
		t.Fatal("not paused")
	}
}

// A state that can't be read comes back restored, without its order and holds, also after an
// update. A key with no open transfer is dropped.
func TestKeepBrokenState(t *testing.T) {
	for _, raw := range []string{"{", `{"v":9}`, `null`, `[1]`} {
		f := newFixture(t)
		_, waiting, dst := f.threeFiles()
		f.s.Shutdown(f.ctx, true)
		f.exec(`UPDATE meta SET value = ? WHERE key = ?`, raw, boardKeyPrefix+waiting.ID)
		f.exec(`UPDATE transfers SET resume = 1 WHERE id = ?`, waiting.ID)
		f.exec(`INSERT INTO meta (key, value, updated_at) VALUES (?, '{}', 0)`, boardKeyPrefix+"gone")
		f.restart()
		if got := f.states(waiting.ID); !slices.Equal(got, []string{"0 held", "1 held", "2 held"}) {
			t.Errorf("%s: %v", raw, got)
		}
		if len(present(dst, "a", "b", "c")) != 0 {
			t.Error("copied")
		}
		if _, ok, err := f.db.GetMeta(f.ctx, boardKeyPrefix+"gone"); ok || err != nil {
			t.Error("the orphan stayed", err)
		}
	}
}

// A shutdown that was to be resumed is out of date once a transfer has been added after it, as by
// an older build of the app.
func TestKeepAfterAnotherBuild(t *testing.T) {
	f := newFixture(t)
	_, waiting, dst := f.threeFiles()
	f.s.Shutdown(f.ctx, true)
	f.seed("9000-aaaaaa", 9000, nil)
	f.restart()
	time.Sleep(1200 * time.Millisecond)
	// The running one is resumed by its row's column, as that build would have. What waited with
	// a hold has no say of its own any more, and comes back restored.
	if len(present(dst, "a", "b", "c")) != 0 {
		t.Fatal("copied")
	}
	if got := f.states(waiting.ID); !slices.Equal(got, []string{"2 held", "0 held", "1 held"}) {
		t.Errorf("%v", got)
	}
}

// Watchers', schedules' and agents' runs, and deletes, don't come back after a quit.
func TestKeepLeavesOthersAlone(t *testing.T) {
	f := newFixture(t)
	f.s.SetLimit(1)
	f.slow()
	var ids []string
	for _, kind := range []OriginKind{OriginWatcher, OriginSchedule, OriginAgent} {
		p, _ := filePlan(t, "a")
		ids = append(ids, f.plan(p, func(s *Spec) { s.Origin = Origin{Kind: kind, ID: "x"} }).ID)
	}
	f.s.Shutdown(f.ctx, false)
	f.restart()
	for _, id := range ids {
		tr := f.get(id)
		var again int
		if err := f.db.R.QueryRow(`SELECT COUNT(*) FROM transfers WHERE retry_of = ?`, id).Scan(&again); err != nil {
			t.Fatal(err)
		}
		if tr.State != StateInterrupted || tr.EndedAt == nil || again != 0 {
			t.Errorf("%s: %s %d", tr.Origin.Kind, tr.State, again)
		}
	}
}

// A kill between Recover's write and anything else leaves the transfers restored, also the ones
// that an update was to go on with.
func TestKeepOverASecondKill(t *testing.T) {
	f := newFixture(t)
	_, waiting, dst := f.threeFiles()
	f.s.Shutdown(f.ctx, true)
	held := New(Options{DB: f.db, Bus: f.bus, Notifier: f.notes, Run: f.s.run})
	// A shutdown that has begun starts nothing, as if the app died right after the write.
	held.stopping.Store(true)
	if err := held.Recover(f.ctx, 0); err != nil {
		t.Fatal(err)
	}
	f.restart()
	time.Sleep(1200 * time.Millisecond)
	open := f.openRows()
	if len(open) != 2 || f.s.Queue().Running != 0 || len(present(dst, "a", "b", "c")) != 0 {
		t.Fatalf("%+v", open)
	}
	if got, want := f.states(waiting.ID), []string{"2 held", "0 held", "1 held"}; !slices.Equal(got, want) {
		t.Errorf("%v", got)
	}
}

// Files that were held or removed stay so when their folder comes back, also when folders are no
// longer split.
func TestKeepSplitHolds(t *testing.T) {
	for _, split := range []bool{true, false} {
		f := newFixture(t)
		p, _, dst := folderPlan(t, "a", "b", "c", "d")
		p.Config = operations.Options{"bwlimit_file": "50K", "transfers": "1"}
		st := f.plan(p)
		f.listed(st.ID, 4)
		f.changed(Changed{Changed: 1})(f.s.Hold([]ItemRef{{st.ID, "0/c"}}, true))
		f.changed(Changed{Changed: 1})(f.s.Skip(f.ctx, []ItemRef{{st.ID, "0/d"}}))
		f.s.Shutdown(f.ctx, true)
		f.restart(func(s *Service) { s.SetQueueFiles(split) })
		open := f.openRows()
		if len(open) != 1 {
			t.Fatalf("%+v", open)
		}
		id := open[0].ID
		if split {
			testutil.Eventually(t, 30*time.Second, "the held file alone", func() bool {
				return slices.Equal(f.states(id), []string{"0/c held"})
			})
		} else {
			time.Sleep(1200 * time.Millisecond)
			if got := f.states(id); !slices.Equal(got, []string{"0 held"}) {
				t.Fatalf("%v", got)
			}
		}
		if got := present(dst, "c", "d"); len(got) != 0 {
			t.Fatalf("split %v: copied %v", split, got)
		}
		item := "0/c"
		if !split {
			item = "0"
		}
		f.changed(Changed{Changed: 1})(f.s.Hold([]ItemRef{{id, item}}, false))
		if tr := f.wait(id); tr.State != StateCompleted {
			t.Fatal(tr.State, tr.Error)
		}
		if got := present(dst, "a", "b", "c", "d"); !slices.Equal(got, []string{"a", "b", "c"}) {
			t.Errorf("split %v: %v", split, got)
		}
	}
}

// A move that ran just before a kill, and wasn't recorded, counts as done.
func TestKeepAMoveThatHappened(t *testing.T) {
	f := newFixture(t)
	f.pause(true)
	p, dst := filePlan(t, "a", "b")
	for i := range p.Steps {
		p.Steps[i].Op = operations.OpMoveFile
	}
	st := f.plan(p, func(s *Spec) { s.Form = operations.Form{Operation: operations.OperationMove} })
	// It had started, moved "a", and was killed.
	f.exec(`UPDATE transfers SET started_ms = 1, state = 'running' WHERE id = ?`, st.ID)
	if err := os.Rename(filepath.Join(p.Steps[0].Src, "a"), filepath.Join(dst, "a")); err != nil {
		t.Fatal(err)
	}
	f.s.stopping.Store(true)
	f.restart()
	f.pause(false)
	open := f.openRows()
	if len(open) != 1 || len(present(dst, "b")) != 0 {
		t.Fatalf("%+v", open)
	}
	f.changed(Changed{Changed: 1})(f.s.Hold([]ItemRef{{open[0].ID, ""}}, false))
	if tr := f.wait(open[0].ID); tr.State != StateCompleted {
		t.Fatal(tr.State, tr.Error)
	}
	if len(present(dst, "a", "b")) != 2 {
		t.Error("not both moved")
	}
}

func TestExportPending(t *testing.T) {
	f := newFixture(t)
	f.pause(true)
	names := []string{"plain", "a,b", `say "x"`, "two\nlines", "=cmd", "+1", "-x", "@y"}
	p, _ := filePlan(t, names...)
	st := f.plan(p)
	f.changed(Changed{Changed: 1})(f.s.Hold([]ItemRef{{st.ID, "1"}}, true))
	out, err := f.s.ExportPending()
	if err != nil || out.Count != len(names) {
		t.Fatal(out.Count, err)
	}
	rows, err := csv.NewReader(strings.NewReader(out.Text)).ReadAll()
	if err != nil || len(rows) != len(names)+1 {
		t.Fatal(len(rows), err)
	}
	for _, row := range rows[1:] {
		for _, cell := range row {
			if strings.ContainsAny(cell[:min(1, len(cell))], "=+-@") {
				t.Errorf("a formula: %q", cell)
			}
		}
	}
	if !strings.HasSuffix(rows[2][2], "/a,b") || rows[2][5] != "Paused" || !strings.HasSuffix(rows[4][2], "/two\nlines") {
		t.Errorf("%q", rows)
	}
	if safeCell("=1") != "'=1" || safeCell("a=1") != "a=1" {
		t.Error("safeCell")
	}
}

const keepKillEnv = "RCUI_KEEP_KILL_DIR"

// TestKeepKilledChild is the run that TestKeepAfterAKill kills: it copies or moves a folder,
// holds two files, removes one, puts one first, and waits to be killed.
func TestKeepKilledChild(t *testing.T) {
	dir := os.Getenv(keepKillEnv)
	if dir == "" {
		t.Skip("run by TestKeepAfterAKill")
	}
	op := os.Getenv(keepKillEnv + "_OP")
	s, _ := killService(t, dir)
	p := killPlan(dir)
	if op == "move" {
		// A moved folder runs whole, so a move is a drop of files.
		p.Steps = nil
		for i := range 8 {
			name := fmt.Sprintf("f%d", i)
			p.Steps = append(p.Steps, operations.Step{Op: operations.OpMoveFile, Src: dir + "/src", SrcRemote: name,
				Dst: ":local,no_clone=true:" + dir + "/dst", DstRemote: name})
		}
		p.Concurrency = 2
	}
	p.Config = operations.Options{"bwlimit_file": "100K", "transfers": "1"}
	form := operations.Form{Operation: operations.Operation(op)}
	st, err := s.Start(context.Background(), Spec{Origin: page, Form: form, Plan: p, noWait: true})
	if err != nil {
		t.Fatal(err)
	}
	item := func(i int) ItemRef {
		if op == "move" {
			return ItemRef{st.ID, fmt.Sprint(i)}
		}
		return ItemRef{st.ID, fmt.Sprintf("0/f%d", i)}
	}
	for len(s.Pending(PendingQuery{}).Items) < 7 {
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := s.Hold([]ItemRef{item(3), item(4)}, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Prioritize([]ItemRef{item(7)}, MoveTop); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Skip(context.Background(), []ItemRef{item(5)}); err != nil {
		t.Fatal(err)
	}
	for {
		time.Sleep(50 * time.Millisecond)
		if done, _ := filepath.Glob(dir + "/dst/f?"); len(done) >= 2 {
			fmt.Println("ready", st.ID)
			time.Sleep(time.Hour)
		}
	}
}

// kill -9 in the middle: the next start runs nothing, with the order, both holds and the removal
// there, resuming takes the rest, and neither that nor a retry brings the removed file back.
func TestKeepAfterAKill(t *testing.T) {
	for _, op := range []string{"copy", "move"} {
		t.Run(op, func(t *testing.T) {
			dir := filepath.ToSlash(t.TempDir())
			for i := range 8 {
				writeFile(t, fmt.Sprintf("%s/src/f%d", dir, i), 100<<10)
			}
			cmd := exec.Command(os.Args[0], "-test.run=^TestKeepKilledChild$", "-test.v")
			cmd.Env = append(os.Environ(), keepKillEnv+"="+dir, keepKillEnv+"_OP="+op)
			out, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			ready := false
			for lines := bufio.NewScanner(out); !ready && lines.Scan(); {
				ready = strings.HasPrefix(lines.Text(), "ready ")
			}
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			if !ready {
				t.Fatal("the child didn't get going")
			}
			count := func() int {
				done, _ := filepath.Glob(dir + "/dst/f?")
				return len(done)
			}
			before := count()

			ctx := context.Background()
			s, _ := killService(t, dir)
			t.Cleanup(func() { s.Shutdown(ctx, false) })
			if err := s.Recover(ctx, 0); err != nil {
				t.Fatal(err)
			}
			time.Sleep(1500 * time.Millisecond)
			if q := s.Queue(); q.Running != 0 || count() != before {
				t.Fatalf("something ran: %+v, %d then %d", q, before, count())
			}
			active, err := s.Active(ctx)
			if err != nil || len(active) != 1 {
				t.Fatal(active, err)
			}
			id, old := active[0].ID, active[0].RetryOf
			removed := func() bool {
				_, err := os.Stat(dir + "/dst/f5")
				return err != nil
			}
			// A retry of the interrupted row leaves the removal out too.
			r, err := s.Retryable(ctx, old)
			if err != nil || len(r.Items) == 0 {
				t.Fatal(r, err)
			}
			for _, it := range r.Items {
				if strings.HasSuffix(it.Source, "/f5") {
					t.Error("the removed file is offered again")
				}
			}
			if was, err := s.get(ctx, old); err != nil || was.Skipped != 1 {
				t.Error("the old row doesn't say that one was removed", was.Skipped, err)
			}
			if _, err := s.Hold([]ItemRef{{Transfer: id}}, false); err != nil {
				t.Fatal(err)
			}
			// The two held files are left, and held.
			testutil.Eventually(t, 30*time.Second, "all but the held copied", func() bool {
				items := s.Pending(PendingQuery{}).Items
				return count() == 5 && len(items) == 2 && items[0].State == operations.ItemHeld && items[1].State == operations.ItemHeld
			})
			for _, i := range []int{3, 4} {
				if _, err := os.Stat(fmt.Sprintf("%s/dst/f%d", dir, i)); err == nil {
					t.Fatalf("f%d was %s", i, op)
				}
			}
			if _, err := s.Hold([]ItemRef{{Transfer: id}}, false); err != nil {
				t.Fatal(err)
			}
			deadline, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			done, err := waitEnded(deadline, s, id)
			if err != nil || done.State != StateCompleted {
				t.Fatal(done.State, done.Error, err)
			}
			if !removed() {
				t.Fatal("the removed file was taken")
			}
			if op == "copy" {
				if err := os.RemoveAll(dir + "/dst"); err != nil {
					t.Fatal(err)
				}
				retry, err := s.Retry(ctx, old, nil)
				if err != nil {
					t.Fatal(err)
				}
				if done, err := waitEnded(deadline, s, retry.ID); err != nil || done.State != StateCompleted || !removed() || count() != 7 {
					t.Fatal(done.State, done.Error, err, count())
				}
			}
			for i := range 8 {
				if i == 5 {
					continue
				}
				b, err := os.ReadFile(fmt.Sprintf("%s/dst/f%d", dir, i))
				if err != nil || len(b) != 100<<10 {
					t.Errorf("f%d: %v", i, err)
				}
			}
			if left, _ := filepath.Glob(dir + "/src/f?"); op == "move" && !slices.Equal(left, []string{dir + "/src/f5"}) {
				t.Errorf("left in the source: %v", left)
			}
		})
	}
}
