package transfers

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rclone/rclone-ui/core/internal/testutil"
	"github.com/rclone/rclone-ui/core/notifications"
	"github.com/rclone/rclone-ui/core/operations"
)

// slow starts a copy that runs until it is stopped.
func (f *fixture) slow(spec ...func(*Spec)) Started {
	f.t.Helper()
	src := filepath.Join(f.t.TempDir(), "big.bin")
	writeFile(f.t, src, 2<<20)
	s := Spec{Origin: page, Form: formOf(f.t, "copy", operations.CopyArgs{
		Sources: []string{src}, Destination: memory(), Options: groupsOf("config", `{"bwlimit_file":"10K"}`),
	})}
	for _, fn := range spec {
		fn(&s)
	}
	st, err := f.s.Start(f.ctx, s)
	if err != nil {
		f.t.Fatal(err)
	}
	return st
}

// quick starts a copy of one small file.
func (f *fixture) quick(spec ...func(*Spec)) (Started, string) {
	f.t.Helper()
	src, dst := filepath.Join(f.t.TempDir(), "small"), f.t.TempDir()
	writeFile(f.t, src, 10)
	s := Spec{Origin: page, Form: formOf(f.t, "copy", operations.CopyArgs{Sources: []string{src}, Destination: dst})}
	for _, fn := range spec {
		fn(&s)
	}
	st, err := f.s.Start(f.ctx, s)
	if err != nil {
		f.t.Fatal(err)
	}
	return st, src
}

func (f *fixture) state(id string, want State) {
	f.t.Helper()
	testutil.Eventually(f.t, 10*time.Second, id+" "+string(want), func() bool { return f.get(id).State == want })
}

func (f *fixture) stop(id string) {
	f.t.Helper()
	if err := f.s.Stop(f.ctx, id); err != nil {
		f.t.Fatal(err)
	}
}

type ownerOf struct {
	mu    sync.Mutex
	ended []State
}

func (o *ownerOf) Quiet(State, string, *Summary) bool { return false }

func (o *ownerOf) Ended(t Transfer) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.ended = append(o.ended, t.State)
}

func (o *ownerOf) states() []State {
	o.mu.Lock()
	defer o.mu.Unlock()
	return slices.Clone(o.ended)
}

func TestTransfersWaitTheirTurn(t *testing.T) {
	f := newFixture(t)
	f.s.SetLimit(1)
	first := f.slow()
	second, _ := f.quick()
	third, _ := f.quick()
	for _, st := range []Started{second, third} {
		if tr := f.get(st.ID); tr.State != StateQueued || tr.StartedAt != nil {
			t.Fatalf("%s %s started %v, want queued", st.ID, tr.State, tr.StartedAt)
		}
		if got := f.notes.events(st.Seq); len(got) != 0 {
			t.Fatalf("a waiting transfer notified %v", got)
		}
		if open, err := f.s.Open(f.ctx, st.ID); err != nil || !open {
			t.Fatalf("a waiting transfer is not open: %v %v", open, err)
		}
	}
	f.stop(first.ID)
	a, b := f.wait(second.ID), f.wait(third.ID)
	if a.State != StateCompleted || b.State != StateCompleted {
		t.Fatalf("states %s %s", a.State, b.State)
	}
	if *a.StartedAt > *b.StartedAt {
		t.Error("the later one started first")
	}
	want := []notifications.NotificationEvent{notifications.NotificationEventJobStarted, notifications.NotificationEventJobCompleted}
	if got := f.notes.events(second.Seq); !slices.Equal(got, want) {
		t.Errorf("notified %v", got)
	}
}

func TestStopAWaitingTransfer(t *testing.T) {
	f := newFixture(t)
	f.s.SetLimit(1)
	first := f.slow()
	owner := &ownerOf{}
	gone, _ := f.quick(func(s *Spec) { s.Owner = owner })
	next, _ := f.quick()
	f.stop(gone.ID)
	tr := f.wait(gone.ID)
	if tr.State != StateStopped || tr.StartedAt != nil || tr.EndedAt == nil {
		t.Fatalf("state %s started %v ended %v", tr.State, tr.StartedAt, tr.EndedAt)
	}
	if got := owner.states(); !slices.Equal(got, []State{StateStopped}) {
		t.Errorf("the owner heard %v", got)
	}
	if err := f.s.Stop(f.ctx, gone.ID); !errors.Is(err, ErrNotRunning) {
		t.Errorf("second stop: %v", err)
	}
	if got := f.get(next.ID).State; got != StateQueued {
		t.Fatalf("stopping a waiting one took a slot away: %s", got)
	}
	f.stop(first.ID)
	if got := f.wait(next.ID).State; got != StateCompleted {
		t.Fatalf("the next one %s", got)
	}
}

func TestChangingTheLimit(t *testing.T) {
	f := newFixture(t)
	f.s.SetLimit(1)
	a, b, c := f.slow(), f.slow(), f.slow()
	f.state(b.ID, StateQueued)
	f.s.SetLimit(2)
	f.state(b.ID, StateRunning)
	f.state(c.ID, StateQueued)
	f.s.SetLimit(1)
	d, _ := f.quick()
	f.state(a.ID, StateRunning)
	f.state(b.ID, StateRunning)
	f.stop(a.ID)
	f.wait(a.ID)
	f.state(c.ID, StateQueued)
	f.state(d.ID, StateQueued)
	f.s.SetLimit(0)
	f.state(c.ID, StateRunning)
	if got := f.wait(d.ID).State; got != StateCompleted {
		t.Fatalf("d %s", got)
	}
	f.stop(b.ID)
	f.stop(c.ID)
	f.wait(b.ID)
	f.wait(c.ID)
}

func TestStopAllStartsNothing(t *testing.T) {
	f := newFixture(t)
	f.s.SetLimit(1)
	ids := []Started{f.slow(), f.slow(), f.slow()}
	if n, err := f.s.StopAll(f.ctx); err != nil || n != 3 {
		t.Fatalf("stopped %d: %v", n, err)
	}
	for i, st := range ids {
		tr := f.wait(st.ID)
		if tr.State != StateStopped || (i > 0) != (tr.StartedAt == nil) {
			t.Errorf("%d: %s started %v", i, tr.State, tr.StartedAt)
		}
	}
	next, _ := f.quick()
	if got := f.wait(next.ID).State; got != StateCompleted {
		t.Fatalf("after StopAll: %s", got)
	}
}

func TestAWaitingTransferThatFails(t *testing.T) {
	f := newFixture(t)
	f.s.SetLimit(1)
	first := f.slow()
	st, src := f.quick()
	if err := os.Remove(src); err != nil {
		t.Fatal(err)
	}
	f.stop(first.ID)
	if got := f.wait(st.ID).State; got != StateFailed {
		t.Fatalf("state %s", got)
	}
	f.settled()
	if got := f.toasts(); len(got) != 1 {
		t.Errorf("toasts %+v, want the failure that Start couldn't answer with", got)
	}
}

func TestReadyRunsAfterAWait(t *testing.T) {
	f := newFixture(t)
	calls := 0
	ready := func(s *Spec) {
		s.Ready = func(context.Context) error { calls++; return errors.New("no longer so") }
	}
	at, _ := f.quick(ready)
	if got := f.wait(at.ID).State; got != StateCompleted || calls != 0 {
		t.Fatalf("without a wait: %s, %d calls", got, calls)
	}
	f.s.SetLimit(1)
	first := f.slow()
	st, src := f.quick(ready)
	f.stop(first.ID)
	tr := f.wait(st.ID)
	if tr.State != StateFailed || !strings.Contains(tr.Error, "no longer so") || calls != 1 {
		t.Fatalf("state %s error %q, %d calls", tr.State, tr.Error, calls)
	}
	if _, err := os.Stat(src); err != nil {
		t.Fatal(err)
	}
}

func TestStopWaitingLeavesARunningOne(t *testing.T) {
	f := newFixture(t)
	f.s.SetLimit(1)
	first, second := f.slow(), f.slow()
	if ok, err := f.s.StopWaiting(f.ctx, first.ID); ok || err != nil {
		t.Fatalf("a running one: %v %v", ok, err)
	}
	if ok, err := f.s.StopWaiting(f.ctx, second.ID); !ok || err != nil {
		t.Fatalf("a waiting one: %v %v", ok, err)
	}
	if got := f.wait(second.ID).State; got != StateStopped {
		t.Fatalf("state %s", got)
	}
	f.state(first.ID, StateRunning)
	f.stop(first.ID)
	f.wait(first.ID)
}

// A first bisync fails at once, so Start still answers with its error while others wait.
func TestFirstBisyncDoesNotWait(t *testing.T) {
	f := newFixture(t)
	f.s.SetLimit(1)
	first := f.slow()
	one, two := t.TempDir(), t.TempDir()
	writeFile(t, filepath.Join(one, "a"), 1)
	writeFile(t, filepath.Join(two, "b"), 1)
	_, err := f.s.Start(f.ctx, Spec{Origin: page,
		Form: operations.BisyncArgs{Source: one, Destination: two}.Form()})
	if err == nil || !operations.IsFirstRun(err.Error()) {
		t.Fatalf("Start = %v, want the first run's refusal", err)
	}
	waiting, _ := f.quick()
	f.state(waiting.ID, StateQueued)
	f.stop(first.ID)
	if got := f.wait(waiting.ID).State; got != StateCompleted {
		t.Fatalf("state %s", got)
	}
}

func TestShutdownKeepsWaitingTransfers(t *testing.T) {
	f := newFixture(t)
	f.s.SetLimit(1)
	first := f.slow()
	second, third := f.slow(), f.slow()
	f.s.Shutdown(f.ctx, true)
	// The running one ends, and the waiting ones stay as they are.
	for _, st := range []Started{first, second, third} {
		tr := f.get(st.ID)
		want := StateQueued
		if st == first {
			want = StateInterrupted
		}
		if tr.State != want || (tr.EndedAt == nil) != (want == StateQueued) || !tr.Resume {
			t.Errorf("%s: %s ended %v resume %v", st.ID, tr.State, tr.EndedAt, tr.Resume)
		}
	}
	if tr := f.get(second.ID); tr.StartedAt != nil {
		t.Error("a waiting transfer started during the shutdown")
	}
	f.s.SetLimit(0)

	next := New(Options{DB: f.db, Bus: f.bus, Notifier: f.notes, Run: f.s.run})
	t.Cleanup(func() { next.Shutdown(context.Background(), false) })
	next.SetLimit(1)
	if err := next.Recover(f.ctx, 0); err != nil {
		t.Fatal(err)
	}
	active, err := next.Active(f.ctx)
	if err != nil || len(active) != 3 {
		t.Fatalf("active %v: %v", active, err)
	}
	// The new row of the running one goes first, as it did before. The others keep their rows.
	slices.SortFunc(active, func(a, b Transfer) int { return int(a.Seq - b.Seq) })
	if active[0].ID != second.ID || active[1].ID != third.ID || active[2].RetryOf != first.ID {
		t.Errorf("resumed %s %s %s", active[0].ID, active[1].ID, active[2].RetryOf)
	}
	if active[2].State != StateRunning || active[0].QueuePosition != 1 || active[1].QueuePosition != 2 {
		t.Errorf("%+v", active)
	}
}

func TestQueueUnderLoad(t *testing.T) {
	f := newFixture(t)
	f.s.SetLimit(2)
	var (
		mu  sync.Mutex
		ids []string
		wg  sync.WaitGroup
	)
	for i := range 24 {
		src, dst := filepath.Join(t.TempDir(), "s"), t.TempDir()
		writeFile(t, src, 10)
		form := formOf(t, "copy", operations.CopyArgs{Sources: []string{src}, Destination: dst})
		wg.Go(func() {
			st, err := f.s.Start(f.ctx, Spec{Origin: page, Form: form})
			if err != nil {
				t.Error(err)
				return
			}
			mu.Lock()
			ids = append(ids, st.ID)
			mu.Unlock()
			switch i % 4 {
			case 1:
				if err := f.s.Stop(f.ctx, st.ID); err != nil && !errors.Is(err, ErrNotRunning) {
					t.Error(err)
				}
			case 2:
				f.s.SetLimit(1 + i%3)
			}
		})
	}
	wg.Wait()
	for _, id := range ids {
		f.wait(id)
	}
	f.settled()
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	if f.s.queue.busy != 0 || len(f.s.queue.waiting) != 0 || len(f.s.owners) != 0 {
		t.Errorf("busy %d, waiting %d, owners %d", f.s.queue.busy, len(f.s.queue.waiting), len(f.s.owners))
	}
}

// A deletion that waited would later delete what was added to the folder meanwhile.
func TestDeletesAndRenamesDoNotWait(t *testing.T) {
	f := newFixture(t)
	f.s.SetLimit(1)
	first := f.slow()
	queued, _ := f.quick()
	dir := t.TempDir()
	at := func(name string) string {
		p := filepath.Join(dir, name)
		writeFile(t, p, 1)
		return p
	}
	folder := func(name string) string {
		at(name + "/file")
		return filepath.Join(dir, name)
	}
	// Each origin deletes its own files.
	forms := func() []operations.Form {
		dir = t.TempDir()
		return []operations.Form{
			operations.FolderArgs{Path: folder("delete-folder")}.Form(),
			operations.EntriesArgs{Items: []operations.Entry{{Path: folder("entries"), IsDir: true}, {Path: at("entry")}}}.Form(),
			operations.DeleteArgs{Sources: []string{at("delete")}}.Form(),
			operations.PurgeArgs{Sources: []string{folder("purge") + "/"}}.Form(),
			operations.RenameArgs{Items: []operations.RenameItem{{Path: at("old"), NewName: "new"}}}.Form(),
		}
	}
	for _, origin := range []OriginKind{OriginCommander, OriginPage} {
		for _, form := range forms() {
			st, err := f.s.Start(f.ctx, Spec{Origin: Origin{Kind: origin}, Form: form})
			if st.ID == "" {
				t.Fatal(err)
			}
			tr := f.wait(st.ID)
			if tr.StartedAt == nil || tr.State != StateCompleted {
				t.Fatalf("%s from %s: %s %q", form.Operation, origin, tr.State, tr.Error)
			}
		}
	}
	// A remote without a trash refuses a cleanup, at once all the same.
	st, err := f.s.Start(f.ctx, Spec{Origin: page, Form: formOf(t, "cleanup", operations.CleanupArgs{Remote: memory()})})
	if st.ID == "" {
		t.Fatal(err)
	}
	f.wait(st.ID)

	if got := f.get(queued.ID).State; got != StateQueued {
		t.Fatalf("the waiting copy is %s: a deletion gave it a slot", got)
	}
	f.s.mu.Lock()
	busy := f.s.queue.busy
	f.s.mu.Unlock()
	if busy != 1 {
		t.Errorf("busy %d, want only the running copy", busy)
	}
	f.stop(first.ID)
	if got := f.wait(queued.ID).State; got != StateCompleted {
		t.Fatalf("the waiting copy %s", got)
	}
}

// A Stop can land after a transfer was admitted and before its job started.
func TestStoppedBeforeLaunchRunsNothing(t *testing.T) {
	f := newFixture(t)
	release := make(chan struct{})
	f.s.inserted = func(id string) {
		f.stop(id)
		// This holds up the recording of the start, so that the job has time to run.
		held := make(chan struct{})
		go f.db.Write(context.Background(), func(*sql.Tx) error {
			close(held)
			<-release
			return nil
		})
		<-held
	}
	src, dst := filepath.Join(t.TempDir(), "small"), t.TempDir()
	writeFile(t, src, 10)
	started := make(chan Started, 1)
	go func() {
		st, err := f.s.Start(f.ctx, Spec{Origin: page,
			Form: formOf(t, "copy", operations.CopyArgs{Sources: []string{src}, Destination: dst})})
		if err != nil {
			t.Error(err)
		}
		started <- st
	}()
	time.Sleep(500 * time.Millisecond)
	_, err := os.Stat(filepath.Join(dst, "small"))
	close(release)
	if tr := f.wait((<-started).ID); tr.State != StateStopped {
		t.Errorf("state %s", tr.State)
	}
	if err == nil {
		t.Error("a transfer stopped before its launch copied its file")
	}
}

// The files and links that a purge removes are listed with the step that removed them.
func TestAPurgeListsWhatItRemoved(t *testing.T) {
	f := newFixture(t)
	folder := filepath.Join(t.TempDir(), "folder")
	writeFile(t, filepath.Join(folder, "sub", "file"), 3)
	if err := os.Symlink("nowhere", filepath.Join(folder, "link")); err != nil {
		t.Skip("no symlinks:", err)
	}
	st, err := f.s.Start(f.ctx, Spec{Origin: page, Form: operations.FolderArgs{Path: folder}.Form()})
	if err != nil {
		t.Fatal(err)
	}
	tr := f.wait(st.ID)
	if tr.State != StateCompleted || tr.Stats == nil || tr.Stats.Deletes < 2 {
		t.Fatalf("%s %q %+v", tr.State, tr.Error, tr.Stats)
	}
	var files, steps int
	if err := f.db.R.QueryRowContext(f.ctx, `SELECT COUNT(*), COUNT(input) FROM transfer_files WHERE transfer_id = ?`,
		st.ID).Scan(&files, &steps); err != nil {
		t.Fatal(err)
	}
	if files != 2 || steps != 2 {
		t.Errorf("%d files, %d with their step", files, steps)
	}
}
