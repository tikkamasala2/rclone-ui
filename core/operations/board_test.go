package operations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rclone/rclone-ui/core/rclone"
)

func boardPlan(n int) Plan {
	p := Plan{V: 1}
	for i := range n {
		f := fmt.Sprintf("f%02d.txt", i)
		p.Steps = append(p.Steps, Step{Op: OpCopyFile, Src: "/src", SrcRemote: f, Dst: "/dst", DstRemote: f})
	}
	return p
}

func span(from, to int) []string {
	var out []string
	for i := from; i < to; i++ {
		out = append(out, strconv.Itoa(i))
	}
	return out
}

func itemIDs(b *Board, states ...ItemState) []string {
	items, _ := b.List(Filter{States: states}, 0, 0)
	out := []string{}
	for _, it := range items {
		out = append(out, it.ID)
	}
	return out
}

// take takes every item that may run now.
func take(t *testing.T, b *Board) []string {
	t.Helper()
	var out []string
	for b.claimableNow() {
		it, ok := b.Next(context.Background())
		if !ok {
			t.Fatal("Next: no item")
		}
		out = append(out, it.ID)
	}
	return out
}

func (b *Board) claimableNow() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	it, _ := b.claimable()
	return it != nil
}

func TestBoardSlots(t *testing.T) {
	b := NewBoard(boardPlan(35))
	b.setLimit(8)
	if got := take(t, b); !reflect.DeepEqual(got, span(0, 8)) {
		t.Fatalf("took %v", got)
	}
	if c := b.Counts(); c.Running != 8 || c.Waiting != 27 || c.SizesKnown {
		t.Fatalf("counts %+v", c)
	}
	if _, total := b.List(Filter{States: []ItemState{ItemWaiting}}, 0, 5); total != 27 {
		t.Fatalf("%d waiting listed", total)
	}
	b.Settle("3", nil)
	b.Settle("4", errors.New("no"))
	if got := take(t, b); !reflect.DeepEqual(got, []string{"8", "9"}) {
		t.Fatalf("after two ends took %v", got)
	}
	if c := b.Counts(); c.Running != 8 || c.Done != 1 || c.Failed != 1 {
		t.Fatalf("counts %+v", c)
	}
}

func TestBoardMove(t *testing.T) {
	for _, tc := range []struct {
		to   string
		ids  []string
		want []string
	}{
		{MoveTop, []string{"4", "2"}, []string{"2", "4", "0", "1", "3", "5"}},
		{MoveBottom, []string{"3", "0"}, []string{"1", "2", "4", "5", "0", "3"}},
		{MoveUp, []string{"0", "2", "3"}, []string{"0", "2", "3", "1", "4", "5"}},
		{MoveDown, []string{"2", "3", "5"}, []string{"0", "1", "4", "2", "3", "5"}},
	} {
		b := NewBoard(boardPlan(6))
		changed, gone := b.Move(tc.ids, tc.to)
		if len(changed) != len(tc.ids) || len(gone) != 0 {
			t.Errorf("%s: %v %v", tc.to, changed, gone)
		}
		if got := itemIDs(b); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s %v: %v, want %v", tc.to, tc.ids, got, tc.want)
		}
		again := NewBoard(boardPlan(6))
		again.Restore(b.State())
		if got := itemIDs(again); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s restored from %+v: %v, want %v", tc.to, b.State(), got, tc.want)
		}
		if got := take(t, b); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s ran %v, want %v", tc.to, got, tc.want)
		}
	}
	b := NewBoard(boardPlan(2))
	if changed, gone := b.Move([]string{"0", "7"}, "sideways"); changed != nil || len(gone) != 2 {
		t.Errorf("an unknown place: %v %v", changed, gone)
	}
}

func TestBoardHoldAndSkip(t *testing.T) {
	b := NewBoard(boardPlan(4))
	b.setLimit(1)
	b.Hold([]string{"0", "1"}, true)
	if got := take(t, b); !reflect.DeepEqual(got, []string{"2"}) {
		t.Fatalf("took %v", got)
	}
	if changed, gone := b.Hold([]string{"2", "9"}, true); changed != nil || len(gone) != 2 {
		t.Errorf("holding a running item: %v %v", changed, gone)
	}
	if changed, gone := b.Skip([]string{"3", "2"}); !reflect.DeepEqual(changed, []string{"3"}) || !reflect.DeepEqual(gone, []string{"2"}) {
		t.Errorf("skip: %v %v", changed, gone)
	}
	b.Settle("2", nil)
	if !b.Idle() {
		t.Error("only held items, and not idle")
	}
	b.Hold([]string{"1"}, false)
	if b.Idle() {
		t.Error("an item may run, and idle")
	}
	if got := take(t, b); !reflect.DeepEqual(got, []string{"1"}) {
		t.Fatalf("after resume took %v", got)
	}
	b.Settle("1", nil)
	b.Skip([]string{"0"})
	if b.Idle() {
		t.Error("nothing pending, and idle")
	}
	if _, ok := b.Next(context.Background()); ok {
		t.Error("Next on a settled board")
	}
}

func TestBoardWholeHold(t *testing.T) {
	b := NewBoard(boardPlan(3))
	if changed, _ := b.Hold([]string{""}, true); len(changed) != 1 || !b.Idle() || !b.State().Whole {
		t.Fatalf("%v, %+v", changed, b.State())
	}
	b.Hold([]string{""}, false)
	if b.Counts().Waiting != 3 || b.State().Whole {
		t.Errorf("%+v", b.Counts())
	}
}

func TestBoardStartAndPause(t *testing.T) {
	b := NewBoard(boardPlan(5))
	b.setLimit(2)
	take(t, b)
	b.Start([]string{"4"})
	if got := take(t, b); !reflect.DeepEqual(got, []string{"4"}) {
		t.Fatalf("beyond the limit took %v", got)
	}
	b.Settle("0", nil)
	// The extra item holds no slot of the limit.
	if got := take(t, b); !reflect.DeepEqual(got, []string{"2"}) {
		t.Fatalf("took %v", got)
	}
	b.SetPaused(true)
	b.Settle("1", nil)
	b.Settle("2", nil)
	b.Settle("4", nil)
	if got := take(t, b); got != nil || !b.Idle() {
		t.Fatalf("paused took %v", got)
	}
	b.Hold([]string{"3"}, true)
	b.Start([]string{"3"})
	if b.Idle() {
		t.Error("a started item, and idle")
	}
	if got := take(t, b); !reflect.DeepEqual(got, []string{"3"}) {
		t.Fatalf("Start while paused and held took %v", got)
	}
}

func TestBoardNextWakes(t *testing.T) {
	b := NewBoard(boardPlan(2))
	b.SetPaused(true)
	got := make(chan bool)
	ctx, cancel := context.WithCancel(context.Background())
	next := func() {
		_, ok := b.Next(ctx)
		got <- ok
	}
	wait := func(want bool) {
		t.Helper()
		select {
		case ok := <-got:
			if ok != want {
				t.Fatalf("Next: %v", ok)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("Next did not wake")
		}
	}
	go next()
	b.SetPaused(false)
	wait(true)
	b.Hold([]string{"1"}, true)
	go next()
	b.Start([]string{"1"})
	wait(true)
	go next()
	b.Settle("0", nil)
	b.Settle("1", nil)
	wait(false)
	b = NewBoard(boardPlan(1))
	b.SetPaused(true)
	go next()
	cancel()
	wait(false)
}

func TestBoardFixedOrder(t *testing.T) {
	rename := boardPlan(3)
	rename.Concurrency = 1
	for name, p := range map[string]Plan{
		"rename": rename,
		"sync":   {V: 1, Steps: []Step{{Op: OpSync, Src: "/a", Dst: "/b"}}},
		"bisync": {V: 1, Steps: []Step{{Op: OpBisync, Src: "/a", Dst: "/b"}}},
	} {
		b := NewBoard(p)
		for _, call := range []func() ([]string, []string){
			func() ([]string, []string) { return b.Hold([]string{"0"}, true) },
			func() ([]string, []string) { return b.Hold([]string{""}, true) },
			func() ([]string, []string) { return b.Skip([]string{"0"}) },
			func() ([]string, []string) { return b.Move([]string{"0"}, MoveBottom) },
		} {
			if changed, gone := call(); changed != nil || len(gone) != 1 {
				t.Errorf("%s took a change: %v %v", name, changed, gone)
			}
		}
		items, _ := b.List(Filter{}, 0, 0)
		if items[0].Movable || items[0].State != ItemWaiting {
			t.Errorf("%s: %+v", name, items[0])
		}
		if changed, _ := b.Start([]string{"0"}); (changed != nil) != (len(p.Steps) == 1) {
			t.Errorf("%s: Start %v", name, changed)
		}
	}
}

func TestBoardPauseLeavesDeletesAndRenames(t *testing.T) {
	for _, tc := range []struct {
		step Step
		runs bool
	}{
		{Step{Op: OpDelete, Src: "/a"}, true},
		{Step{Op: OpDeleteFile, Src: "/a", SrcRemote: "f"}, true},
		{Step{Op: OpPurge, Src: "/a", SrcRemote: "d"}, true},
		{Step{Op: OpCleanup, Src: "/a"}, true},
		{Step{Op: OpMoveFile, Src: "/a", SrcRemote: "f", Dst: "/a", DstRemote: "g", Rename: true}, true},
		{Step{Op: OpMoveFile, Src: "/a", SrcRemote: "f", Dst: "/b", DstRemote: "f"}, false},
		{Step{Op: OpCopyURL, URL: "https://example.com/x", Dst: "/b", DstRemote: "x"}, false},
		{Step{Op: OpBisync, Src: "/a", Dst: "/b"}, false},
	} {
		b := NewBoard(Plan{V: 1, Steps: []Step{tc.step}})
		b.SetPaused(true)
		if b.claimableNow() != tc.runs {
			t.Errorf("%+v paused: runs %v", tc.step, !tc.runs)
		}
	}
}

func TestBoardItems(t *testing.T) {
	b := NewBoard(Plan{V: 1, Steps: []Step{
		{Op: OpCopy, Src: "gdrive:Photos/trip", Dst: "/dst/trip"},
		{Op: OpCopyURL, URL: "https://example.com/x.zip", Dst: "/dst", DstRemote: "y.zip"},
		{Op: OpPurge, Src: "gdrive:", SrcRemote: "old"},
	}})
	items, total := b.List(Filter{}, 0, 0)
	want := []Item{
		{ID: "0", Name: "trip", Source: "gdrive:Photos/trip", Destination: "/dst/trip", Folder: true},
		{ID: "1", Step: 1, Name: "y.zip", Source: "https://example.com/x.zip", Destination: "/dst/y.zip"},
		{ID: "2", Step: 2, Name: "old", Source: "gdrive:old", Folder: true},
	}
	for i := range want {
		want[i].Size, want[i].State, want[i].Movable = -1, ItemWaiting, true
	}
	if total != 3 || !reflect.DeepEqual(items, want) {
		t.Errorf("%d %+v", total, items)
	}
	if page, total := b.List(Filter{Search: " PHOTOS"}, 0, 10); total != 1 || page[0].ID != "0" {
		t.Errorf("search: %+v", page)
	}
	if page, total := b.List(Filter{}, 2, 2); total != 3 || len(page) != 1 {
		t.Errorf("a last page: %+v", page)
	}
}

func TestBoardState(t *testing.T) {
	b := NewBoard(boardPlan(6))
	b.setLimit(1)
	take(t, b)
	b.Settle("0", nil)
	b.Move([]string{"5"}, MoveTop)
	take(t, b)
	b.Hold([]string{"2"}, true)
	b.Skip([]string{"3"})
	raw, err := json.Marshal(b.State())
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"v":1,"held":["2"],"skipped":["3"],"order":["5"],"done":[0],"whole":false,"restored":false,"finished":1}`
	if string(raw) != want {
		t.Fatalf("%s", raw)
	}
	var state BoardState
	if err := json.Unmarshal(raw, &state); err != nil {
		t.Fatal(err)
	}
	state.Restored = true
	state.Held = append(state.Held, "nothing")
	again := NewBoard(boardPlan(6))
	again.Restore(state)
	if got := itemIDs(again); !reflect.DeepEqual(got, []string{"5", "1", "2", "4", "0", "3"}) {
		t.Errorf("order %v", got)
	}
	// Restored, what waits counts as held until it is resumed, which leaves the hold of one item.
	if c := again.Counts(); c.Waiting != 0 || c.Held != 4 || c.Done != 1 || c.Skipped != 1 || !again.State().Restored || !again.Idle() {
		t.Errorf("%+v", c)
	}
	again.Hold([]string{""}, false)
	if c := again.Counts(); c.Waiting != 3 || c.Held != 1 || again.State().Restored || again.Idle() {
		t.Errorf("resumed: %+v", c)
	}
	state.V = 2
	other := NewBoard(boardPlan(6))
	other.Restore(state)
	if other.Counts().Waiting != 6 {
		t.Error("another version was taken")
	}
}

func copySteps(t *testing.T, n int) (Plan, string) {
	t.Helper()
	src, dst := filepath.ToSlash(t.TempDir()), filepath.ToSlash(t.TempDir())
	p := Plan{V: 1}
	for i := range n {
		f := fmt.Sprintf("f%02d.txt", i)
		write(t, src+"/"+f, "x")
		p.Steps = append(p.Steps, Step{Op: OpCopyFile, Src: src, SrcRemote: f, Dst: dst, DstRemote: f})
	}
	return p, dst
}

func runBoard(t *testing.T, ctx context.Context, p Plan, b *Board) (*Record, chan error) {
	t.Helper()
	rec := NewRecord(p)
	group := rclone.UIGroup("test", strings.ReplaceAll(t.Name(), "/", "-"))
	t.Cleanup(func() { rclone.DeleteGroup(context.Background(), group) })
	done := make(chan error, 1)
	go func() {
		_, err := rclone.Run(ctx, rclone.CallOpts{Group: group}, func(ctx context.Context) error {
			return p.Run(ctx, "", rec, b)
		})
		done <- err
	}()
	return rec, done
}

func ended(t *testing.T, done chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(10 * time.Second):
		t.Fatal("the plan did not end")
		return nil
	}
}

func TestRunBoardSkipped(t *testing.T) {
	p, dst := copySteps(t, 4)
	b := NewBoard(p)
	b.Skip([]string{"1", "3"})
	rec, done := runBoard(t, context.Background(), p, b)
	if err := ended(t, done); err != nil {
		t.Fatal(err)
	}
	for i, s := range rec.Steps() {
		skipped := i%2 == 1
		if !s.Ended || s.Skipped != skipped || s.Err != nil || exists(dst+"/"+p.Steps[i].SrcRemote) == skipped {
			t.Errorf("step %d: %+v", i, s)
		}
	}
}

func TestRunBoardStopped(t *testing.T) {
	p, dst := copySteps(t, 3)
	b := NewBoard(p)
	b.Hold([]string{"1"}, true)
	b.Skip([]string{"2"})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rec, done := runBoard(t, ctx, p, b)
	for deadline := time.Now().Add(5 * time.Second); !b.Idle(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("never idle")
		}
	}
	select {
	case err := <-done:
		t.Fatalf("ended with a held item: %v", err)
	default:
	}
	cancel()
	_ = ended(t, done)
	steps := rec.Steps()
	if !steps[0].Ended || steps[0].Err != nil || !exists(dst+"/f00.txt") {
		t.Errorf("done: %+v", steps[0])
	}
	if !steps[1].Ended || !errors.Is(steps[1].Err, context.Canceled) || exists(dst+"/f01.txt") {
		t.Errorf("held: %+v", steps[1])
	}
	if !steps[2].Skipped || steps[2].Err != nil {
		t.Errorf("skipped: %+v", steps[2])
	}
}

func TestRunBoardOrderAndDone(t *testing.T) {
	p, dst := copySteps(t, 3)
	p.Config = Options{"transfers": "1"}
	b := NewBoard(p)
	b.Restore(BoardState{V: 1, Done: []int{0}})
	b.Move([]string{"2"}, MoveTop)
	rec, done := runBoard(t, context.Background(), p, b)
	if err := ended(t, done); err != nil {
		t.Fatal(err)
	}
	if exists(dst+"/f00.txt") || !exists(dst+"/f01.txt") || !exists(dst+"/f02.txt") {
		t.Error("the wrong files were copied")
	}
	if s := rec.Steps()[0]; !s.Ended || s.Err != nil || s.Skipped {
		t.Errorf("done before: %+v", s)
	}
}

func TestBoardConcurrent(t *testing.T) {
	const n = 100
	b := NewBoard(boardPlan(n))
	b.setLimit(4)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var (
		mu      sync.Mutex
		ran     = map[string]int{}
		skipped = map[string]int{}
		workers sync.WaitGroup
		others  sync.WaitGroup
	)
	for range 8 {
		workers.Go(func() {
			for {
				it, ok := b.Next(ctx)
				if !ok {
					return
				}
				mu.Lock()
				ran[it.ID]++
				mu.Unlock()
				b.Settle(it.ID, nil)
			}
		})
	}
	stop := make(chan struct{})
	pick := func() []string { return []string{strconv.Itoa(rand.IntN(n)), strconv.Itoa(rand.IntN(n))} }
	for _, change := range []func(){
		func() { ids := pick(); b.Hold(ids, true); b.Hold(ids, false) },
		func() { b.Move(pick(), []string{MoveTop, MoveUp, MoveDown, MoveBottom}[rand.IntN(4)]) },
		func() {
			changed, _ := b.Skip(pick()[:1])
			mu.Lock()
			defer mu.Unlock()
			for _, id := range changed {
				skipped[id]++
			}
		},
		func() { b.Start(pick()[:1]) },
		func() { b.SetPaused(true); b.Counts(); b.State(); b.Idle(); b.SetPaused(false) },
	} {
		others.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
					change()
					time.Sleep(10 * time.Microsecond)
				}
			}
		})
	}
	workers.Wait()
	close(stop)
	others.Wait()
	if ctx.Err() != nil {
		t.Fatalf("stuck: %+v", b.Counts())
	}
	for _, id := range span(0, n) {
		if ran[id]+skipped[id] != 1 {
			t.Errorf("item %s ran %d times and was skipped %d times", id, ran[id], skipped[id])
		}
	}
	if c := b.Counts(); c.Done+c.Skipped != n || !slices.Equal(itemIDs(b, ItemWaiting, ItemHeld, ItemRunning), []string{}) {
		t.Errorf("%+v", c)
	}
}

func TestBoardHoldsAWaitingPlanWhole(t *testing.T) {
	b := NewBoard(Plan{Steps: []Step{{Op: OpSync, Src: "/a", Dst: "/b"}}})
	if !b.HoldWaiting(true) || !b.Idle() || !b.State().Whole {
		t.Fatal("a waiting sync wasn't held")
	}
	restored := NewBoard(Plan{Steps: []Step{{Op: OpSync, Src: "/a", Dst: "/b"}}})
	restored.Restore(b.State())
	if !restored.Idle() || !restored.HoldWaiting(false) || restored.Idle() {
		t.Fatal("the hold wasn't restored, or not let go")
	}
	if _, ok := restored.Next(context.Background()); !ok || restored.HoldWaiting(true) {
		t.Fatal("a started plan was held whole")
	}
}

func TestBoardIgnoresThePauseUntilTheNext(t *testing.T) {
	b := NewBoard(Plan{Steps: []Step{{Op: OpCopy, Src: "/a", Dst: "/b"}}})
	b.SetPaused(true)
	b.IgnorePause()
	if b.Idle() || b.Pauses() {
		t.Fatal("still paused")
	}
	b.SetPaused(true)
	if !b.Idle() || !b.Pauses() {
		t.Fatal("not paused again")
	}
	if d := NewBoard(Plan{Steps: []Step{{Op: OpPurge, Src: "/a"}}}); d.Pauses() {
		t.Fatal("the pause doesn't stop a purge")
	}
}

// A folder that was done before a restart is no folder of this board's run: rclone counts none of
// its files now, and it may well have been split.
func TestWholeFoldersLeavesOutWhatWasDone(t *testing.T) {
	p := Plan{V: 1, Concurrency: 2, Steps: []Step{
		{Op: OpCopy, Src: "/a", Dst: "/to/a"}, {Op: OpCopy, Src: "/b", Dst: "/to/b"},
	}}
	b := NewBoard(p)
	b.Restore(BoardState{V: boardVersion, Done: []int{0}, Finished: 1})
	if open, all := b.WholeFolders(); open != 0 || all != 0 {
		t.Errorf("%d of %d whole folders", open, all)
	}
}
