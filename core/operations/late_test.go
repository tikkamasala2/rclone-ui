package operations

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rclone/rclone/fs"
)

// heldCopy starts a split copy of src whose listed files are all held.
func heldCopy(t *testing.T, p Plan, ids ...string) (*liveRun, *Board) {
	t.Helper()
	b := NewBoard(p)
	b.Restore(*held(ids...))
	r := start(t, p, b)
	until(t, "listed and held", func() bool { c := b.Counts(); return c.Held == len(ids) && !b.Listing() })
	return r, b
}

// A file that appears in the source after the listing is copied in a later round, and a new
// folder with it. A file that the user removed stays out.
func TestSplitLateFilesAreCopied(t *testing.T) {
	for _, emptyDirs := range []bool{false, true} {
		src, dst := filepath.ToSlash(t.TempDir())+"/src", filepath.ToSlash(t.TempDir())+"/dst"
		writeAt(t, src+"/a", "a", oldTime)
		writeAt(t, src+"/gone", "gone", oldTime)
		writeAt(t, src+"/sub/b", "b", oldTime)
		p := Plan{V: 1, Steps: []Step{{Op: OpCopy, Src: src, Dst: dst, CreateEmptySrcDirs: emptyDirs}}}
		r, b := heldCopy(t, p, "0/a", "0/gone", "0/sub/b")
		if changed, _ := b.Skip([]string{"0/gone"}); len(changed) != 1 {
			t.Fatal("not removed")
		}
		writeAt(t, src+"/late", "late", oldTime)
		writeAt(t, src+"/sub/late", "late", oldTime)
		writeAt(t, src+"/new/deeper/late", "late", oldTime)
		b.Hold([]string{"0/a", "0/sub/b"}, false)
		if err := r.wait(t); err != nil {
			t.Fatal(err)
		}
		if errs := stepErrors(r.rec); errs[0] != "" {
			t.Error(errs)
		}
		want := map[string]string{"a": "a", "sub/b": "b", "late": "late", "sub/late": "late", "new/deeper/late": "late"}
		if d := diff(want, contents(t, dst)); d != "" {
			t.Errorf("emptyDirs %v:\n%s", emptyDirs, d)
		}
		if c := b.Counts(); c.Done != 5 || c.Skipped != 1 {
			t.Errorf("%+v", c)
		}
	}
}

// A source that keeps growing gets a bounded number of rounds. What is left is said, and no empty
// folder is made for it.
func TestSplitLateFilesBounded(t *testing.T) {
	src, dst := filepath.ToSlash(t.TempDir()), filepath.ToSlash(t.TempDir())+"/dst"
	writeAt(t, src+"/a", "a", oldTime)
	from, remote := newFaulty(t, src)
	var lists atomic.Int64
	from.onList = func(_ context.Context, dir string, entries fs.DirEntries) (fs.DirEntries, error) {
		if dir == "" {
			n := lists.Add(1)
			// Each listing of the root leaves a file behind it, in a folder of its own.
			writeAt(t, src+"/d"+strconv.FormatInt(n, 10)+"/f", "x", oldTime)
		}
		return entries, nil
	}
	p := Plan{V: 1, Steps: []Step{{Op: OpCopy, Src: remote, Dst: dst, CreateEmptySrcDirs: true}}}
	out := runExpand(t, p, true)
	err := out.rec.Steps()[0].Err
	if err == nil || !strings.Contains(err.Error(), "added after the copy started") {
		t.Fatalf("error %v", err)
	}
	if !out.rec.Steps()[0].Partial {
		t.Error("the step isn't partial, so a retry would miss the files")
	}
	if n := lists.Load(); n > 12 {
		t.Errorf("%d listings", n)
	}
	entries, _ := os.ReadDir(dst)
	for _, e := range entries {
		if e.IsDir() {
			if inner, _ := os.ReadDir(dst + "/" + e.Name()); len(inner) == 0 {
				t.Errorf("an empty folder %s", e.Name())
			}
		}
	}
}

// A late file whose name differs only in case from one that was listed isn't copied over it, and
// this is said.
func TestSplitLateTwinIsSaid(t *testing.T) {
	bucket := fmt.Sprintf(":memory:latesaid%d/root", runs.Add(1))
	putMemory(t, bucket, "a.txt", "held")
	dst := filepath.ToSlash(t.TempDir())
	p := Plan{V: 1, Steps: []Step{{Op: OpCopy, Src: bucket, Dst: dst}}}
	r, b := heldCopy(t, p, "0/a.txt", "0/held")
	putMemory(t, bucket, "A.TXT")
	b.Hold([]string{"0/a.txt", "0/held"}, false)
	r.wait(t)
	if err := r.rec.Steps()[0].Err; err == nil || !strings.HasPrefix(err.Error(), "1 file was added") {
		t.Errorf("error %v", err)
	}
	if got := contents(t, dst)["a.txt"]; got != "a.txt" {
		t.Errorf("a.txt is %q", got)
	}
}

// A destination listing that fails only when the last pass makes it can't fail a copy that
// rclone's own CopyDir completes.
func TestSplitLastPassListingFailure(t *testing.T) {
	for _, config := range []Options{nil, {"ignore_existing": "true"}} {
		src, dst := filepath.ToSlash(t.TempDir()), filepath.ToSlash(t.TempDir())
		writeAt(t, src+"/sub/a", "a", oldTime)
		writeAt(t, src+"/sub/b", "b", oldTime)
		writeAt(t, dst+"/sub/a", "a", oldTime)
		to, remote := newFaulty(t, dst)
		var lists atomic.Int64
		to.onList = func(_ context.Context, dir string, entries fs.DirEntries) (fs.DirEntries, error) {
			if dir == "" && lists.Add(1) > 1 {
				return nil, errors.New("500 passing")
			}
			return entries, nil
		}
		p := Plan{V: 1, Steps: []Step{{Op: OpCopy, Src: src, Dst: remote}}, Config: config}
		out := runExpand(t, p, true)
		if out.failed || out.stats.GetErrors() != 0 {
			t.Errorf("%v: %v, %d errors", config, stepErrors(out.rec), out.stats.GetErrors())
		}
		if lists.Load() < 2 {
			t.Errorf("the last pass didn't list: %d", lists.Load())
		}
		if got := contents(t, dst); got["sub/b"] != "b" {
			t.Errorf("%v", got)
		}
	}
}

// While folders wait to be listed, the total is still growing.
func TestBoardGrowing(t *testing.T) {
	a, _, _ := folder(t, OpCopy, 2)
	z, _, _ := folder(t, OpCopy, 2)
	p := Plan{V: 1, Steps: []Step{a.Steps[0], z.Steps[0]}}
	b := NewBoard(p)
	b.Restore(*held("1"))
	if !b.Counts().Growing {
		t.Error("nothing is listed yet")
	}
	r := start(t, p, b)
	until(t, "the first copied", func() bool { return b.Counts().Done == 2 && b.Idle() })
	if !b.Counts().Growing {
		t.Error("the held folder isn't listed yet")
	}
	b.Hold([]string{"1"}, false)
	r.wait(t)
	if b.Counts().Growing {
		t.Error("all are listed")
	}
}

// Every file removed is a stopped transfer; the step says so.
func TestSplitEveryFileRemoved(t *testing.T) {
	for _, done := range []bool{false, true} {
		p, _, dst := folder(t, OpCopy, 3)
		b := NewBoard(p)
		ids := []string{"0/f00000", "0/f00001", "0/f00002"}
		if done {
			ids = ids[1:]
		}
		b.Restore(*held(ids...))
		r := start(t, p, b)
		until(t, "held", func() bool { return b.Counts().Held == len(ids) && !b.Listing() && b.Idle() })
		b.Skip(ids)
		r.wait(t)
		if got := r.rec.Steps()[0].Emptied; got == done {
			t.Errorf("done %v: emptied %v (%s)", done, got, dst)
		}
	}
}

// The removed files of a folder can be put back for as long as anything else of the transfer is
// still to be done, also when it is only held.
func TestSplitUndoWhileOtherFolderIsHeld(t *testing.T) {
	a, _, adst := folder(t, OpCopy, 2)
	z, _, _ := folder(t, OpCopy, 2)
	p := Plan{V: 1, Steps: []Step{a.Steps[0], z.Steps[0]}}
	b := NewBoard(p)
	b.Restore(*held("0/f00001", "1/f00000"))
	r := start(t, p, b)
	until(t, "the others copied", func() bool { c := b.Counts(); return c.Done == 2 && c.Held == 2 && b.Idle() })
	b.Skip([]string{"0/f00001"})
	time.Sleep(100 * time.Millisecond)
	changed, gone := b.Unskip([]string{"0/f00001"})
	if len(changed) != 1 || len(gone) != 0 {
		t.Errorf("changed %v gone %v", changed, gone)
	}
	b.Hold([]string{"0/f00001", "1/f00000"}, false)
	if err := r.wait(t); err != nil || !exists(adst+"/f00001") {
		t.Error(err, tree(t, adst))
	}
}
