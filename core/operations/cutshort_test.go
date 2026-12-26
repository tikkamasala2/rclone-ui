package operations

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/rclone/rclone/fs"

	"github.com/rclone/rclone-ui/core/logs/rclonelog"
)

// stopAt returns a context that is stopped as soon as rclone logs msg, before anything else runs.
func stopAt(t *testing.T, msg string) context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	return rclonelog.Listen(ctx, func(said string) {
		if said == msg {
			cancel()
		}
	})
}

// stopWhileListing returns a context that is stopped by the first listing of f.
func stopWhileListing(t *testing.T, f *faulty) context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	f.onList = func(_ context.Context, _ string, entries fs.DirEntries) (fs.DirEntries, error) {
		cancel()
		return entries, nil
	}
	return ctx
}

// memJournal is a journal that steps may write to at once.
type memJournal struct {
	mu sync.Mutex
	journal
}

func (j *memJournal) Moving(id string, s Seen) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.journal.Moving(id, s)
}
func (j *memJournal) Moved(id string) { j.mu.Lock(); defer j.mu.Unlock(); j.journal.Moved(id) }

func runStopped(t *testing.T, ctx context.Context, p Plan, split bool) (StepRecord, *Board, journal) {
	t.Helper()
	b, rec, j := NewBoard(p), NewRecord(p), &memJournal{journal: journal{}}
	b.noSplit = !split
	b.SetJournal(j)
	_ = startWith(t, ctx, p, b, rec).wait(t)
	if ctx.Err() == nil {
		t.Fatal("it was never stopped")
	}
	return rec.Steps()[0], b, j.journal
}

// rclone returns no error for a folder that is stopped while no file is being copied. It isn't
// done: not in the record, the board or the journal.
func TestAFolderStoppedWhileListedIsNotDone(t *testing.T) {
	for name, p := range map[string]Plan{
		"copy":   {Steps: []Step{{Op: OpCopy}}},
		"split":  {Steps: []Step{{Op: OpCopy}}},
		"move":   {Steps: []Step{{Op: OpMove, DeleteEmptySrcDirs: true, RemoveSrc: true}}},
		"sync":   {Steps: []Step{{Op: OpSync}}},
		"bisync": {Steps: []Step{{Op: OpBisync}}, Bisync: Options{"resync": true, "workdir": t.TempDir()}},
	} {
		t.Run(name, func(t *testing.T) {
			src, dst := filepath.ToSlash(t.TempDir()), filepath.ToSlash(t.TempDir())
			write(t, src+"/a", "a")
			write(t, src+"/sub/b", "b")
			from, remote := newFaulty(t, src)
			p.V, p.Steps[0].Src, p.Steps[0].Dst = PlanVersion, remote, dst
			step, b, j := runStopped(t, stopWhileListing(t, from), p, name == "split")
			if !errors.Is(step.Err, context.Canceled) {
				t.Errorf("error %v", step.Err)
			}
			if done := b.State().Done; len(done) != 0 || b.Counts().Done != 0 {
				t.Errorf("done %v, %+v", done, b.Counts())
			}
			if j["0"].Done {
				t.Error("the journal says that it was moved")
			}
			if len(contents(t, src)) != 2 {
				t.Error("the source changed")
			}
		})
	}
}

// The last pass of a split folder makes its empty folders. Stopped there, the folder isn't done.
func TestASplitFolderStoppedInItsLastPassIsNotDone(t *testing.T) {
	src, dst := filepath.ToSlash(t.TempDir()), filepath.ToSlash(t.TempDir())
	write(t, src+"/a", "a")
	// Only the last pass runs rclone's CopyDir, which logs this.
	step, _, _ := runStopped(t, stopAt(t, foundAll), Plan{V: 1, Steps: []Step{{Op: OpCopy, Src: src, Dst: dst}}}, true)
	if !errors.Is(step.Err, context.Canceled) || !step.Partial {
		t.Errorf("error %v, partial %v", step.Err, step.Partial)
	}
}

// A folder that a stopped move hasn't made at the destination stays at the source.
func TestAStoppedMoveKeepsAnEmptyFolder(t *testing.T) {
	src, dst := filepath.ToSlash(t.TempDir())+"/empty", filepath.ToSlash(t.TempDir())+"/empty"
	if err := os.MkdirAll(src, 0o700); err != nil {
		t.Fatal(err)
	}
	from, remote := newFaulty(t, src)
	runStopped(t, stopWhileListing(t, from), Plan{V: 1, Steps: []Step{{Op: OpMove, Src: remote, Dst: dst,
		CreateEmptySrcDirs: true, DeleteEmptySrcDirs: true, RemoveSrc: true}}}, false)
	if !exists(src) && !exists(dst) {
		t.Error("the folder is gone")
	}
}

// A stop that comes when every file has been moved, and rclone hasn't returned yet, counts as a
// stop. Running the move again finds nothing left, and succeeds.
func TestAMoveStoppedAtItsEndRunsAgain(t *testing.T) {
	src, dst := filepath.ToSlash(t.TempDir())+"/folder", filepath.ToSlash(t.TempDir())+"/folder"
	write(t, src+"/a", "a")
	_, remote := newFaulty(t, src)
	p := Plan{V: 1, Steps: []Step{{Op: OpMove, Src: remote, Dst: dst, DeleteEmptySrcDirs: true, RemoveSrc: true}}}
	step, _, _ := runStopped(t, stopAt(t, "Deleted"), p, false)
	if step.Err == nil || !exists(src) || exists(src+"/a") || content(dst+"/a") != "a" {
		t.Fatalf("error %v, source %v, %v", step.Err, exists(src), contents(t, dst))
	}
	p.Steps[0].Again = true
	rec, err := runPlan(t, p)
	if err != nil || rec.Steps()[0].Err != nil || exists(src) || content(dst+"/a") != "a" {
		t.Errorf("again: %v %v, source %v", err, rec.Steps()[0].Err, exists(src))
	}
}

// What was through before the stop stays done. Taken for stopped, its retry would fail, because
// the source is gone.
func TestAFinishedRenameStaysDone(t *testing.T) {
	src, dst := filepath.ToSlash(t.TempDir()), filepath.ToSlash(t.TempDir())
	write(t, src+"/folder/a", "a")
	step, b, j := runStopped(t, stopAt(t, dirMoved), Plan{V: 1, Steps: []Step{{Op: OpMove, Src: src + "/folder",
		Dst: dst + "/folder", DeleteEmptySrcDirs: true, RemoveSrc: true}}}, false)
	if step.Err != nil || len(b.State().Done) != 1 || !j["0"].Done || content(dst+"/folder/a") != "a" {
		t.Errorf("error %v, done %v, journal %+v", step.Err, b.State().Done, j)
	}
}

func TestAFinishedFileStaysDone(t *testing.T) {
	src, dst := filepath.ToSlash(t.TempDir()), filepath.ToSlash(t.TempDir())
	write(t, src+"/a", "a")
	_, remote := newFaulty(t, src)
	step, b, j := runStopped(t, stopAt(t, "Deleted"), Plan{V: 1, Steps: []Step{{Op: OpMoveFile, Src: remote,
		SrcRemote: "a", Dst: dst, DstRemote: "a"}}}, false)
	if step.Err != nil || len(b.State().Done) != 1 || !j["0"].Done || exists(src+"/a") {
		t.Errorf("error %v, done %v, journal %+v", step.Err, b.State().Done, j)
	}
}
