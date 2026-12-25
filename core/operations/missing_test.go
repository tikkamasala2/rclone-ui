package operations

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

type journal map[string]Seen

func (j journal) Seen(id string) (Seen, bool) { s, ok := j[id]; return s, ok }
func (j journal) Moving(id string, s Seen)    { j[id] = s }
func (j journal) Moved(id string) {
	s := j[id]
	s.Done = true
	j[id] = s
}

// A move whose source is missing counts as done only when that is proven.
func TestMovedIsProven(t *testing.T) {
	then := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	at := func(t *testing.T, path, data string, mod time.Time) {
		t.Helper()
		write(t, path, data)
		if err := os.Chtimes(path, mod, mod); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name  string
		tried bool
		setup func(t *testing.T, src, dst string)
		done  bool
	}{
		{"it arrived", true, func(t *testing.T, _, dst string) { at(t, dst+"/a", "data", then) }, true},
		{"it wasn't being moved", false, func(t *testing.T, _, dst string) { at(t, dst+"/a", "data", then) }, false},
		{"another size", true, func(t *testing.T, _, dst string) { at(t, dst+"/a", "dat", then) }, false},
		{"another time", true, func(t *testing.T, _, dst string) { at(t, dst+"/a", "data", then.Add(time.Hour)) }, false},
		{"not at the destination", true, func(t *testing.T, _, dst string) { write(t, dst+"/b", "data") }, false},
		{"the folder is gone", true, func(t *testing.T, src, dst string) {
			at(t, dst+"/a", "data", then)
			if err := os.RemoveAll(src); err != nil {
				t.Fatal(err)
			}
		}, false},
		{"the folder can't be read", true, func(t *testing.T, src, dst string) {
			if runtime.GOOS == "windows" || os.Getuid() == 0 {
				t.Skip("no permissions to take away")
			}
			at(t, dst+"/a", "data", then)
			if err := os.Chmod(src, 0); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(src, 0o700) })
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src, dst := filepath.ToSlash(t.TempDir())+"/src", filepath.ToSlash(t.TempDir())
			write(t, src+"/other", "x")
			tc.setup(t, src, dst)
			p := Plan{V: PlanVersion, Steps: []Step{{Op: OpMoveFile, Src: src, SrcRemote: "a", Dst: dst, DstRemote: "a"}}}
			b := NewBoard(p)
			j := journal{}
			if tc.tried {
				j["0"] = Seen{Size: 4, Mod: then}
			}
			b.SetJournal(j)
			rec := NewRecord(p)
			if err := p.Run(context.Background(), "", rec, b); err != nil {
				t.Fatal(err)
			}
			got := rec.Steps()[0].Err
			if (got == nil) != tc.done {
				t.Fatalf("done %v, want %v: %v", got == nil, tc.done, got)
			}
			if got != nil && !strings.Contains(got.Error(), "The source can't be found") {
				t.Errorf("%v", got)
			}
		})
	}
}

// A folder that is left where a drive was mounted is empty, and is not a source with nothing left
// to do.
func TestUnmountedSource(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("drives have letters")
	}
	left := filepath.ToSlash(t.TempDir())
	for _, op := range []string{OpCopy, OpMove} {
		dst := filepath.ToSlash(t.TempDir())
		p := Plan{V: PlanVersion, Steps: []Step{{Op: op, Src: left, Dst: dst, SrcMount: left}}}
		rec, err := runPlan(t, p)
		if got := rec.Steps()[0].Err; err != nil || got == nil || !strings.Contains(got.Error(), "The source can't be found") {
			t.Errorf("%s: %v %v", op, err, got)
		}
	}
}

// A bucket lists a folder that isn't there as an empty one.
func TestEmptyPrefixOfAStepTriedBefore(t *testing.T) {
	// The bucket is there, and nothing is under "none".
	bucket := ":memory:gone" + t.Name()
	putMemory(t, bucket+"/root", "other")
	p := Plan{V: PlanVersion, Steps: []Step{{Op: OpMove, Src: bucket + "/root/none", Dst: filepath.ToSlash(t.TempDir()), Again: true}}}
	rec, err := runPlan(t, p)
	if got := rec.Steps()[0].Err; err != nil || got == nil || !strings.Contains(got.Error(), "The source can't be found") {
		t.Errorf("%v %v", err, got)
	}
}

// A drive that goes away while a step runs can leave an empty folder that ends the step well.
func TestUnmountedDuringAStep(t *testing.T) {
	src, dst := filepath.ToSlash(t.TempDir()), filepath.ToSlash(t.TempDir())
	write(t, src+"/a", "x")
	calls := 0
	stillThere := mounted
	mounted = func(point string) bool { calls++; return point == "" || calls == 1 }
	t.Cleanup(func() { mounted = stillThere })
	p := Plan{V: PlanVersion, Steps: []Step{{Op: OpCopy, Src: src, Dst: dst, SrcMount: src}}}
	rec, err := runPlan(t, p)
	if got := rec.Steps()[0].Err; err != nil || got == nil || !strings.Contains(got.Error(), "The source can't be found") {
		t.Errorf("%v %v", err, got)
	}
}

// A restored transfer that never started has tried nothing, and its bucket folder may have gone
// while the app was closed.
func TestEmptyPrefixOfARestoredStep(t *testing.T) {
	bucket := ":memory:restored" + t.Name()
	putMemory(t, bucket+"/root", "other")
	p := Plan{V: PlanVersion, Steps: []Step{{Op: OpMove, Src: bucket + "/root/none", Dst: filepath.ToSlash(t.TempDir())}}}
	b := NewBoard(p)
	b.Restore(BoardState{V: 1})
	rec := NewRecord(p)
	if err := p.Run(context.Background(), "", rec, b); err != nil {
		t.Fatal(err)
	}
	if got := rec.Steps()[0].Err; got == nil || !strings.Contains(got.Error(), "The source can't be found") {
		t.Errorf("%v", got)
	}
}

// A move of a folder that was done just before a kill, and not recorded, says what is true.
func TestAMoveThatMayHaveHappened(t *testing.T) {
	src, dst := filepath.ToSlash(t.TempDir())+"/src", filepath.ToSlash(t.TempDir())
	write(t, dst+"/a", "x")
	p := Plan{V: PlanVersion, Steps: []Step{{Op: OpMove, Src: src, Dst: dst}}}
	b := NewBoard(p)
	b.SetJournal(journal{"0": {}})
	rec := NewRecord(p)
	if err := p.Run(context.Background(), "", rec, b); err != nil {
		t.Fatal(err)
	}
	if got := rec.Steps()[0].Err; got == nil || !strings.Contains(got.Error(), "may have been moved") {
		t.Errorf("%v", got)
	}
}

// A folder that is left where a drive was mounted takes nothing: it is on the system's disk.
func TestUnmountedDestination(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("drives have letters")
	}
	for _, op := range []string{OpCopy, OpMove, OpMoveFile, OpSync} {
		src, left := filepath.ToSlash(t.TempDir()), filepath.ToSlash(t.TempDir())
		write(t, src+"/a", "x")
		s := Step{Op: op, Src: src, Dst: left, DstMount: left}
		if op == OpMoveFile {
			s.SrcRemote, s.DstRemote = "a", "a"
		}
		rec, err := runPlan(t, Plan{V: PlanVersion, Steps: []Step{s}})
		got := rec.Steps()[0].Err
		if got == nil || !strings.Contains(got.Error(), "The destination can't be found") {
			t.Errorf("%s: %v %v", op, err, got)
		}
		if exists(left+"/a") || !exists(src+"/a") {
			t.Errorf("%s: files went to the folder", op)
		}
	}
}

// A sync from a folder that is left of an unmounted drive would delete everything.
func TestUnmountedSourceOfASync(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("drives have letters")
	}
	left, dst := filepath.ToSlash(t.TempDir()), filepath.ToSlash(t.TempDir())
	write(t, dst+"/keep", "x")
	_, err := runPlan(t, Plan{V: PlanVersion, Steps: []Step{{Op: OpSync, Src: left, Dst: dst, SrcMount: left}}})
	if err == nil || !exists(dst+"/keep") {
		t.Errorf("%v", err)
	}
}
