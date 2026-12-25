package operations

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rclone/rclone/fs"
	"github.com/rclone/rclone/fs/accounting"
	"github.com/rclone/rclone/fs/cache"
	"github.com/rclone/rclone/fs/object"

	"github.com/rclone/rclone-ui/core/rclone"
)

type liveRun struct {
	rec    *Record
	board  *Board
	done   chan error
	cancel context.CancelFunc
	stats  *accounting.StatsInfo
}

// start runs p in the background with board b.
func start(t *testing.T, p Plan, b *Board) *liveRun {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	group := "test/live/" + strconv.FormatInt(runs.Add(1), 10)
	r := &liveRun{rec: NewRecord(p), board: b, done: make(chan error, 1), cancel: cancel,
		stats: accounting.StatsGroup(ctx, group)}
	go func() {
		_, err := rclone.Run(ctx, rclone.CallOpts{Group: group}, func(ctx context.Context) error {
			return p.Run(ctx, "", r.rec, b)
		})
		r.done <- err
	}()
	t.Cleanup(func() {
		cancel()
		r.done <- <-r.done
		rclone.DeleteGroup(context.Background(), group)
	})
	return r
}

// startWith runs p in the background under ctx.
func startWith(t *testing.T, ctx context.Context, p Plan, b *Board, rec *Record) *liveRun {
	t.Helper()
	group := "test/live/" + strconv.FormatInt(runs.Add(1), 10)
	r := &liveRun{rec: rec, board: b, done: make(chan error, 1), cancel: func() {},
		stats: accounting.StatsGroup(ctx, group)}
	go func() {
		_, err := rclone.Run(ctx, rclone.CallOpts{Group: group}, func(ctx context.Context) error {
			return p.Run(ctx, "", rec, b)
		})
		r.done <- err
	}()
	t.Cleanup(func() { rclone.DeleteGroup(context.Background(), group) })
	return r
}

func (r *liveRun) wait(t *testing.T) error {
	t.Helper()
	select {
	case err := <-r.done:
		r.done <- err
		return err
	case <-time.After(2 * time.Minute):
		t.Fatalf("the plan did not end: %+v", r.board.Counts())
		return nil
	}
}

func until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); !ok(); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("never: " + what)
		}
	}
}

func (b *Board) listing() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, f := range b.folders {
		if f.listing && f.blocked == 0 {
			return true
		}
	}
	return false
}

// folder makes a folder with n files named f00000 and on, and a plan that copies or moves it.
func folder(t *testing.T, op string, n int) (Plan, string, string) {
	t.Helper()
	src, dst := filepath.ToSlash(t.TempDir())+"/src", filepath.ToSlash(t.TempDir())+"/dst"
	for i := range n {
		write(t, fmt.Sprintf("%s/f%05d", src, i), strconv.Itoa(i))
	}
	return Plan{V: 1, Steps: []Step{{Op: op, Src: src, Dst: dst}}}, src, dst
}

func held(ids ...string) *BoardState {
	return &BoardState{V: 1, Held: ids}
}

func TestSplitSkippedFileIsLeftOut(t *testing.T) {
	p, src, dst := folder(t, OpCopy, 3)
	write(t, src+"/sub/[a] *?{b}", "s")
	b := NewBoard(p)
	b.Restore(*held("0/f00001", "0/sub/[a] *?{b}"))
	r := start(t, p, b)
	until(t, "both held and the rest copied", func() bool {
		return exists(dst+"/f00000") && exists(dst+"/f00002") && b.Idle()
	})
	if changed, gone := b.Skip([]string{"0/f00001", "0/sub/[a] *?{b}", "0/f00000"}); len(changed) != 2 || len(gone) != 1 {
		t.Errorf("changed %v gone %v", changed, gone)
	}
	if err := r.wait(t); err != nil {
		t.Fatal(err)
	}
	step := r.rec.Steps()[0]
	for _, f := range []string{"f00001", "sub/[a] *?{b}"} {
		if !exists(src+"/"+f) || exists(dst+"/"+f) {
			t.Errorf("%s was copied", f)
		}
	}
	if !exists(dst+"/f00000") || !exists(dst+"/f00002") || step.Err != nil || step.Removed != 2 || step.Partial {
		t.Errorf("%+v", step)
	}
	slices.Sort(step.Except)
	if !slices.Equal(step.Except, []string{"f00001", "sub/[a] *?{b}"}) {
		t.Errorf("except %q", step.Except)
	}
	if c := b.Counts(); c.Done != 2 || c.Skipped != 2 || c.Failed+c.Waiting+c.Held+c.Listing != 0 {
		t.Errorf("%+v", c)
	}
}

// A step that leaves files out, as a retry's does, leaves them out whether it is split or not,
// also under filters that include.
func TestSplitExceptIsLeftOut(t *testing.T) {
	for _, split := range []bool{true, false} {
		p, src, dst := folder(t, OpCopy, 3)
		write(t, src+"/sub/x", "x")
		p.Steps[0].Except = []string{"f00001", "sub/x"}
		p.Filter = Options{"include": "**", "filter": []any{"!", "+ **"}}
		out := runExpand(t, p, split)
		if out.failed || out.split != split || !exists(src+"/f00001") || !exists(src+"/sub/x") ||
			exists(dst+"/f00001") || exists(dst+"/sub/x") || !exists(dst+"/f00000") || !exists(dst+"/f00002") {
			t.Errorf("split %v: %v %v", split, stepErrors(out.rec), tree(t, dst))
		}
	}
}

func TestSplitHeldFileDelaysOnlyItsFolder(t *testing.T) {
	a, _, adst := folder(t, OpCopy, 4)
	z, _, zdst := folder(t, OpCopy, 4)
	p := Plan{V: 1, Steps: []Step{a.Steps[0], z.Steps[0]}, Concurrency: 2}
	// An empty folder is made by the last pass.
	for i := range p.Steps {
		p.Steps[i].CreateEmptySrcDirs = true
		if err := os.MkdirAll(p.Steps[i].Src+"/empty", 0o700); err != nil {
			t.Fatal(err)
		}
	}
	b := NewBoard(p)
	b.Restore(*held("0/f00002"))
	r := start(t, p, b)
	until(t, "the other folder done", func() bool { return exists(zdst+"/empty") && b.Idle() })
	if exists(adst+"/empty") || exists(adst+"/f00002") || !exists(adst+"/f00003") {
		t.Errorf("the held folder: %v", tree(t, adst))
	}
	if s := r.rec.Steps(); s[0].Ended || !s[1].Ended || s[1].Err != nil {
		t.Errorf("%+v", s)
	}
	b.Hold([]string{"0/f00002"}, false)
	if err := r.wait(t); err != nil || !exists(adst+"/empty") || !exists(adst+"/f00002") {
		t.Fatal(err, tree(t, adst))
	}
}

func TestSplitCopyTwice(t *testing.T) {
	p, _, _ := folder(t, OpCopy, 20)
	first := runExpand(t, p, true)
	again := runExpand(t, p, true)
	if first.stats.GetTransfers() != 20 || again.stats.GetTransfers() != 0 || !again.split || again.failed {
		t.Errorf("%d then %d", first.stats.GetTransfers(), again.stats.GetTransfers())
	}
}

func TestSplitTwoFoldersWithTheSameNames(t *testing.T) {
	a, _, adst := folder(t, OpCopy, 30)
	z, zsrc, zdst := folder(t, OpCopy, 30)
	p := Plan{V: 1, Steps: []Step{a.Steps[0], z.Steps[0]}, Filter: a.Filter}
	b := NewBoard(p)
	b.Restore(*held("1/f00003"))
	r := start(t, p, b)
	until(t, "idle", b.Idle)
	b.Skip([]string{"1/f00003"})
	if err := r.wait(t); err != nil {
		t.Fatal(err)
	}
	if len(tree(t, adst)) != 30 || len(tree(t, zdst)) != 29 || !exists(zsrc+"/f00003") || exists(zdst+"/f00003") {
		t.Errorf("%d %d", len(tree(t, adst)), len(tree(t, zdst)))
	}
}

func TestSplitHoldsAtMostFiveThousandFiles(t *testing.T) {
	if testing.Short() {
		t.Skip()
	}
	p, src, dst := folder(t, OpCopy, 12000)
	b := NewBoard(p)
	r := start(t, p, b)
	most := 0
	until(t, "moved", func() bool {
		b.mu.Lock()
		most = max(most, b.files)
		b.mu.Unlock()
		select {
		case err := <-r.done:
			r.done <- err
			return true
		default:
			return false
		}
	})
	if err := r.wait(t); err != nil {
		t.Fatal(err)
	}
	c := b.Counts()
	if most > maxListed || most < 100 || c.Done != 12000 || len(files(t, dst)) != 12000 || len(files(t, src)) != 12000 {
		t.Errorf("held %d files at most, %+v", most, c)
	}
}

// A listing that waits for room gives way: it isn't idle while files can run, it is when all are
// held, and a stop ends it.
func TestSplitFullBoardHeldAndStopped(t *testing.T) {
	p, src, dst := folder(t, OpCopy, maxListed+200)
	b := NewBoard(p)
	ids := make([]string, maxListed+200)
	for i := range ids {
		ids[i] = fmt.Sprintf("0/f%05d", i)
	}
	b.Restore(*held(ids...))
	r := start(t, p, b)
	until(t, "full and idle", func() bool { c := b.Counts(); return c.Held == maxListed && b.Idle() })
	r.cancel()
	if err := r.wait(t); !errors.Is(err, context.Canceled) && err != nil {
		t.Fatal(err)
	}
	step := r.rec.Steps()[0]
	if !step.Ended || !errors.Is(step.Err, context.Canceled) || !step.Partial {
		t.Errorf("%+v", step)
	}
	if len(tree(t, src)) != maxListed+200 || exists(dst) && len(tree(t, dst)) != 0 {
		t.Error("something was copied")
	}
}

// slow delays a transfer's reads, so that a listing and a stop can be met in the middle.
func slow(p Plan) Plan {
	p.Config = Options{"bwlimit_file": "1k", "transfers": "2"}
	return p
}

func TestSplitStopPauseAndHoldDuringTheListing(t *testing.T) {
	for i := range 30 {
		r := rand.New(rand.NewPCG(3, uint64(i)))
		p, src, dst := folder(t, OpCopy, 0)
		n := 0
		for d := range 30 {
			for f := range 10 {
				write(t, fmt.Sprintf("%s/d%02d/f%d", src, d, f), "content")
				n++
			}
		}
		b := NewBoard(p)
		run := start(t, p, b)
		time.Sleep(time.Duration(r.IntN(8000)) * time.Microsecond)
		kind := i % 3
		switch kind {
		case 0:
			run.cancel()
		case 1:
			b.SetPaused(true)
		case 2:
			b.Hold([]string{""}, true)
		}
		if kind != 0 {
			until(t, "idle", func() bool {
				select {
				case err := <-run.done:
					run.done <- err
					return true
				default:
					return b.Idle()
				}
			})
			// A folder that is still being listed isn't idle, and what was listed stays.
			count := func() int { return len(files(t, dst)) }
			before := count()
			time.Sleep(20 * time.Millisecond)
			if count() != before {
				t.Fatalf("%d: copied while idle", i)
			}
			if kind == 1 {
				b.SetPaused(false)
			} else {
				b.Hold([]string{""}, false)
			}
		}
		err := run.wait(t)
		at, from := files(t, dst), files(t, src)
		for d := range 30 {
			for f := range 10 {
				name := fmt.Sprintf("d%02d/f%d", d, f)
				if from[name] != "content" || kind != 0 && at[name] != "content" {
					t.Fatalf("%d: %s is %q and %q (%v)", i, name, from[name], at[name], err)
				}
			}
		}
		if s := run.rec.Steps()[0]; !s.Ended || kind != 0 && s.Err != nil || kind == 0 && s.Err == nil && len(at) != n {
			t.Fatalf("%d: %+v with %d copied", i, s, len(at))
		}
	}
}

// files reads every file under root.
func files(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	_ = filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() && !strings.HasSuffix(p, ".partial") {
			if content, err := os.ReadFile(p); err == nil {
				rel, _ := filepath.Rel(root, p)
				out[filepath.ToSlash(rel)] = string(content)
			}
		}
		return nil
	})
	return out
}

// Holds, moves, skips, undos and starts from many goroutines while a copy runs: every file is
// either copied, or was removed and isn't.
func TestSplitActionsAtOnce(t *testing.T) {
	const n = 300
	p, src, dst := folder(t, OpCopy, n)
	p.Config = Options{"transfers": "4"}
	b := NewBoard(p)
	r := start(t, p, b)
	var (
		mu      sync.Mutex
		skipped = map[string]bool{}
		wg      sync.WaitGroup
	)
	stop := make(chan struct{})
	for g := range 4 {
		wg.Go(func() {
			rnd := rand.New(rand.NewPCG(9, uint64(g)))
			for {
				select {
				case <-stop:
					return
				default:
				}
				id := fmt.Sprintf("0/f%05d", rnd.IntN(n))
				switch rnd.IntN(9) {
				case 0:
					b.Hold([]string{id}, true)
				case 1:
					b.Hold([]string{id}, false)
				case 2:
					mu.Lock()
					if changed, _ := b.Skip([]string{id}); len(changed) == 1 {
						skipped[strings.TrimPrefix(id, "0/")] = true
					}
					mu.Unlock()
				case 8:
					mu.Lock()
					if changed, _ := b.Unskip([]string{id}); len(changed) == 1 {
						delete(skipped, strings.TrimPrefix(id, "0/"))
					}
					mu.Unlock()
				case 3:
					b.Start([]string{id})
				case 4:
					b.Move([]string{id}, []string{MoveTop, MoveUp, MoveDown, MoveBottom}[rnd.IntN(4)])
				case 5:
					b.SetPaused(rnd.IntN(2) == 0)
				case 6:
					b.Hold([]string{""}, rnd.IntN(3) == 0)
				case 7:
					b.List(Filter{}, 0, 10)
					b.Counts()
					b.State()
					b.Idle()
				}
				runtime.Gosched()
				time.Sleep(20 * time.Microsecond)
			}
		})
	}
	time.Sleep(300 * time.Millisecond)
	close(stop)
	wg.Wait()
	b.SetPaused(false)
	b.Hold([]string{""}, false)
	if err := r.wait(t); err != nil {
		t.Fatal(err)
	}
	at, from := files(t, dst), files(t, src)
	for i := range n {
		name := fmt.Sprintf("f%05d", i)
		content := strconv.Itoa(i)
		switch {
		case from[name] != content:
			t.Errorf("the source lost %s", name)
		case skipped[name] && at[name] != "":
			t.Errorf("%s was removed from the queue, and copied", name)
		case !skipped[name] && at[name] != content:
			t.Errorf("%s wasn't copied", name)
		}
	}
	if c := b.Counts(); c.Done != n-len(skipped) || c.Skipped != len(skipped) {
		t.Errorf("%+v, %d skipped", c, len(skipped))
	}
}

func TestSplitAllowList(t *testing.T) {
	p, _, _ := folder(t, OpCopy, 1)
	with := func(name, value string) Plan {
		q := p
		q.Config = Options{name: value}
		return q
	}
	if out := runExpand(t, p, true); !out.split {
		t.Fatal("not split without options")
	}
	for name, value := range map[string]string{
		"backup_dir": t.TempDir(), "suffix": ".bak", "compare_dest": t.TempDir(), "copy_dest": t.TempDir(),
		"name_transform": "suffix=.x", "max_transfer": "1G", "max_delete": "3", "max_duration": "1h",
		"order_by": "size", "check_first": "true", "immutable": "true", "fix_case": "true",
		"no_traverse": "true", "no_check_dest": "true", "track_renames": "true", "dry_run": "true",
		"inplace": "true", "ignore_errors": "true", "ignore_case_sync": "true", "max_depth": "1",
		"server_side_across_configs": "true",
	} {
		q := with(name, value)
		if err := q.Check(); err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if b := NewBoard(q); b.steps[0].candidate {
			t.Errorf("%s: may be split", name)
		}
	}
	for _, name := range splitOptions {
		if fs.ConfigOptionsInfo.Get(name) == nil {
			t.Errorf("%s is not an option of rclone's", name)
		}
	}
	// A moved folder is never split.
	move := p
	move.Steps = []Step{p.Steps[0]}
	move.Steps[0].Op = OpMove
	if NewBoard(move).steps[0].candidate {
		t.Error("a move may be split")
	}
	// A rename plan, a dry run and a plan with a folder inside another step's aren't split.
	rename := p
	rename.Concurrency = 1
	other := p
	other.Steps = []Step{p.Steps[0], {Op: OpCopy, Src: p.Steps[0].Src, Dst: p.Steps[0].Dst + "/sub"}}
	file := p
	file.Steps = []Step{p.Steps[0], {Op: OpCopyFile, Src: "/x", SrcRemote: "f", Dst: p.Steps[0].Dst, DstRemote: "F"}}
	beside := p
	beside.Steps = []Step{p.Steps[0], {Op: OpCopyFile, Src: "/x", SrcRemote: "f", Dst: filepath.ToSlash(filepath.Dir(p.Steps[0].Dst)), DstRemote: "dst.txt"}}
	for name, c := range map[string]struct {
		p    Plan
		want []bool
	}{
		"rename": {rename, []bool{false}},
		"nested": {other, []bool{false, false}},
		"inside": {file, []bool{false, false}},
		"beside": {beside, []bool{true, false}},
	} {
		if got := c.p.mayExpand(); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func TestSplitFailedFileOnce(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a file that can't be read")
	}
	var wholeErrors int64
	for _, split := range []bool{false, true} {
		p, src, dst := folder(t, OpCopy, 3)
		write(t, src+"/sub/locked", "l")
		if err := os.Chmod(src+"/sub/locked", 0); err != nil {
			t.Fatal(err)
		}
		p.Steps[0].Dst = ":local,no_clone=true:" + dst
		out := runExpand(t, p, split)
		_ = os.Chmod(src+"/sub/locked", 0o600)
		if !out.failed || !exists(src+"/sub/locked") || exists(dst+"/sub/locked") || !exists(dst+"/f00002") {
			t.Errorf("split %v: %v", split, stepErrors(out.rec))
		}
		if !split {
			wholeErrors = out.stats.GetErrors()
		}
		if split {
			failures, total := out.rec.Failures()
			if len(failures) != 1 || total != 1 || failures[0].Name != "sub/locked" || *failures[0].Step != 0 ||
				out.stats.GetErrors() != wholeErrors || out.rec.Steps()[0].Partial {
				t.Errorf("%+v %d, %d errors, %+v", failures, total, out.stats.GetErrors(), out.rec.Steps()[0])
			}
			if c := out.board.Counts(); c.Done != 3 || c.Failed != 1 {
				t.Errorf("%+v", c)
			}
		}
	}
}

// A folder that is held as a whole before its turn isn't listed, and stays one item.
func TestSplitFolderHeldBeforeItsTurn(t *testing.T) {
	a, _, adst := folder(t, OpCopy, 3)
	z, _, zdst := folder(t, OpCopy, 3)
	p := Plan{V: 1, Steps: []Step{a.Steps[0], z.Steps[0]}}
	b := NewBoard(p)
	b.Hold([]string{"1"}, true)
	r := start(t, p, b)
	until(t, "idle", func() bool { return exists(adst+"/f00002") && b.Idle() })
	items, total := b.List(Filter{States: []ItemState{ItemHeld, ItemWaiting, ItemListing, ItemRunning}}, 0, 0)
	if total != 1 || items[0].ID != "1" || !items[0].Folder || !items[0].Movable || exists(zdst) {
		t.Fatalf("%+v", items)
	}
	b.Hold([]string{"1"}, false)
	if err := r.wait(t); err != nil || !exists(zdst+"/f00002") {
		t.Fatal(err)
	}
}

// A whole hold reaches the files that are listed after it. A step that hasn't said yet whether
// it is split can't be held: it may turn out to be a folder that is copied as one.
func TestSplitWholeHoldTakesLaterFiles(t *testing.T) {
	p, _, _ := folder(t, OpCopy, 0)
	b := NewBoard(p)
	ctx := context.Background()
	step, ok := b.Next(ctx)
	if !ok || !step.expand {
		t.Fatal("not a folder to split")
	}
	add := func(name string) {
		b.Add(ctx, step.ID, Item{Name: name, Size: 1}, &fileWork{remote: name})
	}
	if _, gone := b.Hold([]string{""}, true); len(gone) != 1 || b.Holdable() || b.RunningFolder() {
		t.Fatal("held before it opened", b.Holdable(), b.RunningFolder())
	}
	b.Open(step.ID)
	// A listing can be held before it has found anything, and between files.
	if !b.Holdable() {
		t.Fatal("a listing can't be held")
	}
	add("first")
	if changed, _ := b.Hold([]string{""}, true); len(changed) != 1 || b.Holdable() {
		t.Fatal("not held")
	}
	add("later")
	b.Listed(step.ID)
	c := b.Counts()
	if c.Waiting != 0 || c.Held != 2 || !b.Idle() || !b.State().Whole || b.Holdable() {
		t.Errorf("%+v", c)
	}
	if it, _ := b.claimable(); it != nil {
		t.Errorf("%s may run", it.ID)
	}
	b.Hold([]string{""}, false)
	if c := b.Counts(); c.Held != 0 || c.Waiting != 2 || b.Idle() || !b.Holdable() {
		t.Errorf("let go: %+v", c)
	}
}

// An undone removal puts a file back in its place, until the folder's last pass has started.
// Removing files doesn't start that pass while anything else runs or waits.
func TestSplitUndoRemoval(t *testing.T) {
	p, _, _ := folder(t, OpCopy, 0)
	b := NewBoard(p)
	b.setLimit(1)
	ctx := context.Background()
	step, _ := b.Next(ctx)
	b.Open(step.ID)
	for _, name := range []string{"a", "b", "c", "d"} {
		b.Add(ctx, step.ID, Item{Name: name, Size: 1}, &fileWork{remote: name})
	}
	b.Listed(step.ID)
	ids := func() []string { return itemIDs(b, ItemWaiting, ItemHeld) }
	b.Hold([]string{"0/c"}, true)
	want := ids()
	b.Skip([]string{"0/b", "0/c"})
	if got := b.Removed(step.ID); !slices.Equal(got, []string{"b", "c"}) {
		t.Fatal(got)
	}
	if changed, _ := b.Unskip([]string{"0/b", "0/c"}); len(changed) != 2 || !slices.Equal(ids(), want) {
		t.Fatal(ids(), want)
	}
	if c := b.Counts(); c.Waiting != 3 || c.Held != 1 || c.Skipped != 0 || len(b.Removed(step.ID)) != 0 {
		t.Fatalf("%+v", c)
	}
	a, _ := b.Next(ctx)
	b.Skip([]string{"0/b", "0/c", "0/d"})
	f := b.byID[step.ID].folder
	if b.finishable(f) {
		t.Fatal("the last pass may start while a file runs")
	}
	if changed, _ := b.Unskip([]string{"0/d"}); len(changed) != 1 {
		t.Fatal("no undo while a file runs")
	}
	d, _ := func() (Item, bool) { b.Settle(a.ID, nil); return b.Next(ctx) }()
	b.Settle(d.ID, nil)
	if !b.Finish(ctx, step.ID) {
		t.Fatal("no last pass")
	}
	if _, gone := b.Unskip([]string{"0/b"}); len(gone) != 1 {
		t.Fatal("undone after the last pass started")
	}
	b.Settle(step.ID, nil)
	if got := b.State().Skipped; !slices.Equal(got, []string{"0/b", "0/c"}) || len(b.byID) != 1 {
		t.Fatal(got, len(b.byID))
	}
}

// Names that differ only in case are one file to a destination that ignores case: rclone takes
// one of them and leaves the other, also once the first has moved away. Nothing may be written
// over, and nothing lost.
func TestSplitNamesThatDifferInCase(t *testing.T) {
	dir := t.TempDir()
	write(t, dir+"/probe", "")
	if !exists(dir + "/PROBE") {
		t.Skip("the file system tells names apart by case")
	}
	ctx := context.Background()
	names := []string{"A.txt", "a.txt", "Docs/x", "docs/y", "docs/x", "plain"}
	// The memory backend lists in a random order, so which twin goes varies.
	for range 40 {
		for range 1 {
			bucket := fmt.Sprintf(":memory:twins%d/root", runs.Add(1))
			f, err := cache.Get(ctx, bucket)
			if err != nil {
				t.Fatal(err)
			}
			for _, name := range names {
				info := object.NewStaticObjectInfo(name, oldTime, int64(len(name)), true, nil, nil)
				if _, err := f.Put(ctx, strings.NewReader(name), info); err != nil {
					t.Fatal(err)
				}
			}
			dst := filepath.ToSlash(t.TempDir())
			out := runExpand(t, Plan{V: 1, Steps: []Step{{Op: OpCopy, Src: bucket, Dst: dst}}}, true)
			if !out.split || out.failed {
				t.Fatal("split", out.split, stepErrors(out.rec))
			}
			at, left := files(t, dst), stored(t, bucket)
			found := map[string]int{}
			for _, content := range at {
				found[content]++
			}
			for name := range left {
				found[name]++
			}
			for _, name := range names {
				if found[name] == 0 || left[name] == "" {
					t.Fatalf("%q is %d times in %v and %v", name, found[name], at, left)
				}
			}
		}
	}
}
