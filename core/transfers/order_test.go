package transfers

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/rclone/rclone-ui/core/internal/testutil"
)

func TestQueueOrder(t *testing.T) {
	var q queue[string]
	q.setLimit(1)
	for _, id := range []string{"run", "a", "b", "c", "d"} {
		q.enter(id, id, false)
	}
	order := func(step string, want ...string) {
		t.Helper()
		if got := q.ids(); !slices.Equal(got, want) {
			t.Fatalf("%s: %v, want %v", step, got, want)
		}
	}
	for _, c := range []struct {
		id    string
		to    QueueMove
		moved bool
		want  []string
	}{
		{"c", MoveTop, true, []string{"c", "a", "b", "d"}},
		{"c", MoveUp, false, []string{"c", "a", "b", "d"}},
		{"c", MoveDown, true, []string{"a", "c", "b", "d"}},
		{"b", MoveUp, true, []string{"a", "b", "c", "d"}},
		{"a", MoveBottom, true, []string{"b", "c", "d", "a"}},
		{"a", MoveDown, false, []string{"b", "c", "d", "a"}},
	} {
		if _, moved, ok := q.move(c.id, c.to); !ok || moved != c.moved {
			t.Fatalf("move %s %s: moved %v ok %v", c.id, c.to, moved, ok)
		}
		order(c.id+" "+string(c.to), c.want...)
	}
	if _, _, ok := q.move("run", MoveTop); ok {
		t.Fatal("a running one was moved")
	}
	if got := q.positions(); got["b"] != 1 || got["a"] != 4 || got["run"] != 0 {
		t.Fatalf("positions %v", got)
	}
	q.hold()
	if _, ok := q.force("c"); ok {
		t.Fatal("forced while held")
	}
	q.unhold()
	if _, ok := q.force("c"); !ok {
		t.Fatal("not forced")
	}
	order("force", "b", "d", "a")
	// Two run now, above the limit of one: one end gives no turn.
	if got := q.leave(); len(got) != 0 {
		t.Fatalf("admitted %v over the limit", got)
	}
	if got := q.leave(); !slices.Equal(got, []string{"b"}) {
		t.Fatalf("admitted %v, want b", got)
	}
}

func (f *fixture) places(ids ...Started) []int {
	f.t.Helper()
	out := make([]int, len(ids))
	for i, st := range ids {
		out[i] = f.get(st.ID).QueuePosition
	}
	return out
}

func TestMovedTransfersStartInTheirNewOrder(t *testing.T) {
	f := newFixture(t)
	f.s.SetLimit(1)
	first, a, b, c := f.slow(), f.slow(), f.slow(), f.slow()
	if got := f.places(first, a, b, c); !slices.Equal(got, []int{0, 1, 2, 3}) {
		t.Fatalf("places %v", got)
	}
	if err := f.s.Move(c.ID, MoveTop); err != nil {
		t.Fatal(err)
	}
	if got := f.places(a, b, c); !slices.Equal(got, []int{2, 3, 1}) {
		t.Fatalf("after the move %v", got)
	}
	f.stop(first.ID)
	f.state(c.ID, StateRunning)
	if got := f.places(a, b, c); !slices.Equal(got, []int{1, 2, 0}) {
		t.Fatalf("after its turn %v", got)
	}
	if err := f.s.Move(c.ID, MoveTop); !errors.Is(err, ErrNotWaiting) {
		t.Fatalf("moving a running one: %v", err)
	}
	if err := f.s.Move(a.ID, "sideways"); err == nil {
		t.Fatal("an unknown move was taken")
	}
	if _, err := f.s.StopAll(f.ctx); err != nil {
		t.Fatal(err)
	}
	for _, st := range []Started{a, b, c} {
		f.wait(st.ID)
	}
}

func TestStartNow(t *testing.T) {
	f := newFixture(t)
	f.s.SetLimit(1)
	first, second, third := f.slow(), f.slow(), f.slow()
	if err := f.s.StartNow(third.ID); err != nil {
		t.Fatal(err)
	}
	f.state(third.ID, StateRunning)
	f.state(first.ID, StateRunning)
	f.state(second.ID, StateQueued)
	if err := f.s.StartNow(third.ID); !errors.Is(err, ErrNotWaiting) {
		t.Fatalf("again: %v", err)
	}
	// One end leaves one running, which is the limit, so the second still waits.
	f.stop(first.ID)
	f.wait(first.ID)
	testutil.Eventually(t, 10*time.Second, "the slot given back", func() bool {
		f.s.mu.Lock()
		defer f.s.mu.Unlock()
		return f.s.queue.busy == 1
	})
	f.state(second.ID, StateQueued)
	f.stop(third.ID)
	f.state(second.ID, StateRunning)
	f.stop(second.ID)
	f.wait(second.ID)
	f.wait(third.ID)
}

// StartNow and Move race with Stop, Stop All and each other, and no slot or entry gets lost.
func TestReorderUnderLoad(t *testing.T) {
	f := newFixture(t)
	f.s.SetLimit(1)
	var ids []Started
	for range 8 {
		ids = append(ids, f.slow())
	}
	ignore := func(err error) {
		if err != nil && !errors.Is(err, ErrNotWaiting) && !errors.Is(err, ErrNotRunning) {
			t.Error(err)
		}
	}
	var wg sync.WaitGroup
	for i, st := range ids {
		wg.Go(func() {
			switch i % 4 {
			case 0:
				ignore(f.s.StartNow(st.ID))
			case 1:
				ignore(f.s.Move(st.ID, MoveTop))
				ignore(f.s.StartNow(st.ID))
			case 2:
				ignore(f.s.StartNow(st.ID))
				ignore(f.s.Stop(f.ctx, st.ID))
			case 3:
				if i == 7 {
					_, err := f.s.StopAll(f.ctx)
					ignore(err)
				} else {
					ignore(f.s.Move(st.ID, MoveBottom))
				}
			}
		})
	}
	wg.Wait()
	if _, err := f.s.StopAll(f.ctx); err != nil {
		t.Fatal(err)
	}
	for _, st := range ids {
		f.wait(st.ID)
	}
	f.settled()
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	if f.s.queue.busy != 0 || len(f.s.queue.waiting) != 0 {
		t.Errorf("busy %d, waiting %d", f.s.queue.busy, len(f.s.queue.waiting))
	}
}

func TestShutdownKeepsTheWaitingOrder(t *testing.T) {
	f := newFixture(t)
	f.s.SetLimit(1)
	first, second, third := f.slow(), f.slow(), f.slow()
	if err := f.s.Move(third.ID, MoveTop); err != nil {
		t.Fatal(err)
	}
	f.s.Shutdown(f.ctx, true)
	if err := f.s.Move(second.ID, MoveTop); !errors.Is(err, ErrShuttingDown) {
		t.Errorf("Move in a shutdown: %v", err)
	}
	if err := f.s.StartNow(second.ID); !errors.Is(err, ErrShuttingDown) {
		t.Errorf("StartNow in a shutdown: %v", err)
	}

	next := New(Options{DB: f.db, Bus: f.bus, Notifier: f.notes, Run: f.s.run})
	t.Cleanup(func() { next.Shutdown(context.Background(), false) })
	next.SetLimit(1)
	if err := next.Recover(f.ctx, 0); err != nil {
		t.Fatal(err)
	}
	active, err := next.Active(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	// The running one goes first, then the waiting ones as they were moved.
	places := map[string]int{}
	for _, tr := range active {
		if tr.RetryOf == first.ID && tr.State != StateRunning {
			t.Errorf("the running one is %s", tr.State)
		}
		places[tr.ID] = tr.QueuePosition
	}
	if places[third.ID] != 1 || places[second.ID] != 2 {
		t.Errorf("places %v", places)
	}
	if _, ok, err := f.db.GetMeta(f.ctx, resumeOrderKey); ok || err != nil {
		t.Errorf("the saved order is still there: %v %v", ok, err)
	}
}
