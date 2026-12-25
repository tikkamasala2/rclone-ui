package operations

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rclone/rclone/fs"
	"github.com/rclone/rclone/fs/cache"
	"github.com/rclone/rclone/fs/fserrors"
	"github.com/rclone/rclone/fs/object"
)

// faulty is a remote over another one that can fail in the ways that backends do.
type faulty struct {
	fs.Fs
	name     string
	features *fs.Features
	// onList may fail or change a listing.
	onList func(ctx context.Context, dir string, entries fs.DirEntries) (fs.DirEntries, error)
	// setModTime is "", "fail", "cant", "cantWithoutDelete" (Dropbox, Koofr) or "gone", which
	// removes the file and fails.
	setModTime string
	// onUpload runs before an upload, and may fail or delay it.
	onUpload func(ctx context.Context, remote string) error
	calls    struct{ list, newObject, put, setModTime atomic.Int64 }
}

var faults atomic.Int64

// newFaulty returns a faulty remote over remote, and the string that opens it.
func newFaulty(t *testing.T, remote string) (*faulty, string) {
	t.Helper()
	inner, err := cache.Get(context.Background(), remote)
	if err != nil && !errors.Is(err, fs.ErrorIsFile) {
		t.Fatal(err)
	}
	f := &faulty{Fs: inner, name: "faulty" + strconv.FormatInt(faults.Add(1), 10)}
	features := *inner.Features()
	features.ListP, features.ListR, features.Copy, features.Move, features.DirMove = nil, nil, nil, nil, nil
	features.PutStream, features.OpenWriterAt, features.OpenChunkWriter = nil, nil, nil
	features.IsLocal = false
	f.features = &features
	cache.Put(f.name+":", f)
	return f, f.name + ":"
}

// uploadsUnderAnotherName lets rclone upload beside a file and rename, as on a local disk.
// Without it, an upload that stops in the middle removes the file that it was replacing.
func (f *faulty) uploadsUnderAnotherName() {
	move := f.Fs.Features().Move
	f.features.Move = func(ctx context.Context, src fs.Object, remote string) (fs.Object, error) {
		o, ok := src.(*faultyObject)
		if !ok {
			return nil, fs.ErrorCantMove
		}
		moved, err := move(ctx, o.Object, remote)
		if err != nil {
			return nil, err
		}
		return f.wrap(moved), nil
	}
}

func (f *faulty) Name() string           { return f.name }
func (f *faulty) Root() string           { return "" }
func (f *faulty) String() string         { return f.name }
func (f *faulty) Features() *fs.Features { return f.features }

func (f *faulty) wrap(o fs.Object) fs.Object { return &faultyObject{o, f} }

func (f *faulty) List(ctx context.Context, dir string) (fs.DirEntries, error) {
	f.calls.list.Add(1)
	entries, err := f.Fs.List(ctx, dir)
	if err != nil {
		return nil, err
	}
	for i, e := range entries {
		if o, ok := e.(fs.Object); ok {
			entries[i] = f.wrap(o)
		}
	}
	if f.onList != nil {
		return f.onList(ctx, dir, entries)
	}
	return entries, nil
}

func (f *faulty) NewObject(ctx context.Context, remote string) (fs.Object, error) {
	f.calls.newObject.Add(1)
	o, err := f.Fs.NewObject(ctx, remote)
	if err != nil {
		return nil, err
	}
	return f.wrap(o), nil
}

func (f *faulty) Put(ctx context.Context, in io.Reader, src fs.ObjectInfo, options ...fs.OpenOption) (fs.Object, error) {
	f.calls.put.Add(1)
	if f.onUpload != nil {
		if err := f.onUpload(ctx, src.Remote()); err != nil {
			return nil, err
		}
	}
	o, err := f.Fs.Put(ctx, in, src, options...)
	if err != nil {
		return nil, err
	}
	return f.wrap(o), nil
}

type faultyObject struct {
	fs.Object
	f *faulty
}

func (o *faultyObject) Fs() fs.Info { return o.f }

func (o *faultyObject) Update(ctx context.Context, in io.Reader, src fs.ObjectInfo, options ...fs.OpenOption) error {
	o.f.calls.put.Add(1)
	if o.f.onUpload != nil {
		if err := o.f.onUpload(ctx, src.Remote()); err != nil {
			return err
		}
	}
	return o.Object.Update(ctx, in, src, options...)
}

func (o *faultyObject) SetModTime(ctx context.Context, t time.Time) error {
	o.f.calls.setModTime.Add(1)
	switch o.f.setModTime {
	case "fail":
		return errors.New("setting the time failed")
	case "cant":
		return fs.ErrorCantSetModTime
	case "cantWithoutDelete":
		return fs.ErrorCantSetModTimeWithoutDelete
	case "gone":
		_ = o.Object.Remove(ctx)
		return errors.New("the file is gone")
	}
	return o.Object.SetModTime(ctx, t)
}

// contents is each file under root, without times.
func contents(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	_ = filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			content, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(root, p)
			out[filepath.ToSlash(rel)] = string(content)
		}
		return nil
	})
	return out
}

func writeAt(t *testing.T, p, content string, at time.Time) {
	t.Helper()
	write(t, p, content)
	if err := os.Chtimes(p, at, at); err != nil {
		t.Fatal(err)
	}
}

// A backend that can't set a time, or deletes the file to say so, ends with the same files as
// with rclone's CopyDir, and never with a file less, however old the listing is.
func TestSplitBackendsThatCannotSetTimes(t *testing.T) {
	newer, older := oldTime.Add(time.Hour), oldTime.Add(-time.Hour)
	was := staleAfter
	defer func() { staleAfter = was }()
	for _, mode := range []string{"", "fail", "cant", "cantWithoutDelete", "gone"} {
		for _, config := range []Options{nil, {"update": "true"}, {"ignore_existing": "true"}, {"size_only": "true"}, {"checksum": "true"}, {"ignore_times": "true"}, {"no_update_modtime": "true"}} {
			for _, stale := range []bool{false, true} {
				staleAfter = was
				if stale {
					staleAfter = -time.Minute
				}
				var got [2]map[string]string
				var failed [2]bool
				for k, split := range []bool{false, true} {
					src, dst := filepath.ToSlash(t.TempDir()), filepath.ToSlash(t.TempDir())
					for name, at := range map[string]time.Time{"same": oldTime, "dst-older": older, "dst-newer": newer} {
						writeAt(t, src+"/"+name, "content", oldTime)
						writeAt(t, dst+"/"+name, "content", at)
						writeAt(t, src+"/sub/"+name, "content", oldTime)
						writeAt(t, dst+"/sub/"+name, "CONTENT", at)
					}
					writeAt(t, src+"/new", "content", oldTime)
					f, remote := newFaulty(t, dst)
					f.setModTime = mode
					out := runExpand(t, Plan{V: 1, Steps: []Step{{Op: OpCopy, Src: src, Dst: remote}}, Config: config}, split)
					if out.split != split {
						t.Fatal("split", out.split)
					}
					got[k], failed[k] = contents(t, dst), out.failed
				}
				what := fmt.Sprintf("mode %q config %v stale %v", mode, config, stale)
				if d := diff(got[0], got[1]); d != "" {
					t.Errorf("%s:\n%s", what, d)
				}
				if failed[0] != failed[1] {
					t.Errorf("%s: failed whole %v split %v", what, failed[0], failed[1])
				}
				// "gone" isn't a way that rclone knows to fail: its CopyDir loses the file too.
				if !failed[1] && len(got[1]) != 7 && mode != "gone" {
					t.Errorf("%s: %d files, and success", what, len(got[1]))
				}
			}
		}
	}
}

// One of rclone's fatal errors in a file's copy, which panics, ends its folder and no more.
func TestSplitFatalError(t *testing.T) {
	for _, how := range []string{"panics", "returns"} {
		src, dst := filepath.ToSlash(t.TempDir()), filepath.ToSlash(t.TempDir())
		for i := range 40 {
			write(t, fmt.Sprintf("%s/f%02d", src, i), "x")
		}
		other, otherDst := filepath.ToSlash(t.TempDir()), filepath.ToSlash(t.TempDir())
		write(t, other+"/o", "o")
		to, remote := newFaulty(t, dst)
		to.onUpload = func(_ context.Context, name string) error {
			switch {
			case name != "f10":
				return nil
			case how == "panics":
				fs.Fatalf(nil, "the backend gave up")
			}
			return fserrors.FatalError(errors.New("the disk is full"))
		}
		p := Plan{V: 1, Steps: []Step{{Op: OpCopy, Src: src, Dst: remote}, {Op: OpCopy, Src: other, Dst: otherDst}},
			Config: Options{"transfers": "1"}}
		out := runExpand(t, p, true)
		steps := out.rec.Steps()
		if !out.split || steps[0].Err == nil || !steps[0].Partial || steps[1].Err != nil || !exists(otherDst+"/o") {
			t.Fatalf("%s: %v %+v", how, stepErrors(out.rec), steps)
		}
		if c := out.board.Counts(); c.Waiting+c.Running+c.Held+c.Listing != 0 || c.Failed == 0 {
			t.Errorf("%s: %+v", how, c)
		}
		if n := len(contents(t, dst)); n >= 39 {
			t.Errorf("%s: %d files went on after it", how, n)
		}
	}
}

// What a destination folder that can't be listed holds isn't taken to be missing, and the step
// fails, also when the error doesn't come back.
func TestSplitListingFailures(t *testing.T) {
	for name, c := range map[string]struct {
		dir          string
		source, once bool
		entry        bool // an entry is dropped and counted, without failing the listing
	}{
		"destination sub":        {dir: "sub"},
		"destination sub, once":  {dir: "sub", once: true},
		"destination root":       {dir: ""},
		"destination root, once": {dir: "", once: true},
		"source sub":             {dir: "sub", source: true},
		"source sub, once":       {dir: "sub", source: true, once: true},
		"source entry, once":     {dir: "sub", source: true, once: true, entry: true},
	} {
		for _, config := range []Options{{"ignore_existing": "true"}, {"update": "true"}} {
			src, dst := filepath.ToSlash(t.TempDir()), filepath.ToSlash(t.TempDir())
			for _, file := range []string{"a", "sub/a", "sub/deeper/b", "z/c"} {
				writeAt(t, src+"/"+file, "new "+file, oldTime)
				writeAt(t, dst+"/"+file, "kept "+file, oldTime.Add(time.Hour))
			}
			writeAt(t, src+"/sub/only", "only", oldTime)
			from, srcRemote := newFaulty(t, src)
			to, dstRemote := newFaulty(t, dst)
			broken := to
			if c.source {
				broken = from
			}
			var failures atomic.Int64
			broken.onList = func(ctx context.Context, dir string, entries fs.DirEntries) (fs.DirEntries, error) {
				if dir != c.dir || c.once && failures.Add(1) > 1 {
					return entries, nil
				}
				if c.entry {
					_ = fs.CountError(ctx, errors.New("an entry can't be read"))
					var kept fs.DirEntries
					for _, e := range entries {
						if path.Base(e.Remote()) != "only" {
							kept = append(kept, e)
						}
					}
					return kept, nil
				}
				return nil, errors.New("the listing failed")
			}
			out := runExpand(t, Plan{V: 1, Steps: []Step{{Op: OpCopy, Src: srcRemote, Dst: dstRemote}}, Config: config}, true)
			what := fmt.Sprintf("%s %v", name, config)
			if !out.split || !out.failed {
				t.Errorf("%s: split %v, failed %v %v", what, out.split, out.failed, stepErrors(out.rec))
			}
			got := contents(t, dst)
			for _, file := range []string{"a", "sub/a", "sub/deeper/b", "z/c"} {
				if got[file] != "kept "+file {
					t.Errorf("%s: %s is %q", what, file, got[file])
				}
			}
			if out.stats.GetErrors() == 0 {
				t.Errorf("%s: no error counted", what)
			}
		}
	}
}

// putMemory stores objects in a memory remote.
func putMemory(t *testing.T, remote string, names ...string) {
	t.Helper()
	f, err := cache.Get(context.Background(), remote)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		info := object.NewStaticObjectInfo(name, oldTime, int64(len(name)), true, nil, nil)
		if _, err := f.Put(context.Background(), strings.NewReader(name), info); err != nil {
			t.Fatal(err)
		}
	}
}

// A file that appears in the source after the listing is copied, unless it could overwrite one
// whose name the destination takes to be the same; that one is reported.
func TestSplitLateTwinInCase(t *testing.T) {
	dir := t.TempDir()
	write(t, dir+"/probe", "")
	if !exists(dir + "/PROBE") {
		t.Skip("the file system tells names apart by case")
	}
	bucket := fmt.Sprintf(":memory:late%d/root", runs.Add(1))
	putMemory(t, bucket, "a.txt", "sub/b.txt", "held")
	dst := filepath.ToSlash(t.TempDir())
	p := Plan{V: 1, Steps: []Step{{Op: OpCopy, Src: bucket, Dst: dst}}}
	b := NewBoard(p)
	b.Restore(*held("0/held"))
	r := start(t, p, b)
	until(t, "the others copied", func() bool { return exists(dst+"/a.txt") && exists(dst+"/sub/b.txt") && b.Idle() })
	putMemory(t, bucket, "A.TXT", "SUB/B.TXT", "later")
	b.Hold([]string{"0/held"}, false)
	if err := r.wait(t); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"a.txt": "a.txt", "sub/b.txt": "sub/b.txt", "held": "held", "later": "later"}
	if d := diff(want, contents(t, dst)); d != "" {
		t.Errorf("destination:\n%s", d)
	}
	if e := stepErrors(r.rec)[0]; !strings.HasPrefix(e, "2 files were added") {
		t.Errorf("error %q", e)
	}
}

// Files that were removed are left out by their exact path, also on a source that says it
// ignores case, as a case-sensitive APFS disk does.
func TestSplitExceptIsExact(t *testing.T) {
	for _, split := range []bool{true, false} {
		bucket := fmt.Sprintf(":memory:exact%d/root", runs.Add(1))
		putMemory(t, bucket, "a.txt", "A.txt", "b")
		f, src := newFaulty(t, bucket)
		f.features.CaseInsensitive = true
		to := fmt.Sprintf(":memory:exact%d/root", runs.Add(1))
		out := runExpand(t, Plan{V: 1, Steps: []Step{{Op: OpCopy, Src: src, Dst: to, Except: []string{"a.txt"}}}}, split)
		got := stored(t, to)
		if out.failed || got["A.txt"] == "" || got["b"] == "" || got["a.txt"] != "" {
			t.Errorf("split %v: %v %v", split, got, stepErrors(out.rec))
		}
	}
}

// While the queue is paused or the transfer held, the last pass doesn't start. A file that
// appeared meanwhile is copied before it.
func TestSplitLastPassWaits(t *testing.T) {
	for _, how := range []string{"pause", "whole hold"} {
		src, dst := filepath.ToSlash(t.TempDir()), filepath.ToSlash(t.TempDir())+"/to"
		write(t, src+"/f", "f")
		if err := os.MkdirAll(src+"/empty", 0o700); err != nil {
			t.Fatal(err)
		}
		p := Plan{V: 1, Steps: []Step{{Op: OpCopy, Src: src, Dst: dst, CreateEmptySrcDirs: true}}}
		b := NewBoard(p)
		if how == "pause" {
			b.Restore(*held("0/f"))
		} else {
			b.Restore(BoardState{V: 1, Whole: true})
		}
		r := start(t, p, b)
		until(t, "listed", b.Idle)
		if how == "pause" {
			b.SetPaused(true)
		}
		b.Start([]string{"0/f"})
		until(t, "f copied", func() bool { return exists(dst+"/f") && b.Idle() })
		time.Sleep(50 * time.Millisecond)
		if exists(dst + "/empty") {
			t.Errorf("%s: the last pass ran", how)
		}
		write(t, src+"/later", "l")
		if how == "pause" {
			b.SetPaused(false)
		} else {
			b.Hold([]string{""}, false)
		}
		if err := r.wait(t); err != nil || !exists(dst+"/empty") || !exists(dst+"/later") {
			t.Errorf("%s: %v %v", how, err, contents(t, dst))
		}
	}
}

// A split folder is listed twice, once for its files and once by the last pass, which by then
// finds every folder in the destination too. It asks nothing else of a remote than CopyDir does.
func TestSplitRequests(t *testing.T) {
	src := filepath.ToSlash(t.TempDir())
	for d := range 10 {
		for i := range 30 {
			write(t, fmt.Sprintf("%s/d%d/f%d", src, d, i), "x")
		}
	}
	var got [2][2][5]int64
	for k, split := range []bool{false, true} {
		dst := filepath.ToSlash(t.TempDir())
		for round := range 2 {
			from, srcRemote := newFaulty(t, src)
			to, dstRemote := newFaulty(t, dst)
			out := runExpand(t, Plan{V: 1, Steps: []Step{{Op: OpCopy, Src: srcRemote, Dst: dstRemote}}}, split)
			if out.failed || out.split != split {
				t.Fatal(stepErrors(out.rec))
			}
			got[k][round] = [5]int64{from.calls.list.Load(), to.calls.list.Load(), to.calls.newObject.Load(),
				to.calls.put.Load(), to.calls.setModTime.Load()}
		}
	}
	for round, name := range []string{"first copy", "again"} {
		whole, split := got[0][round], got[1][round]
		t.Logf("%s of 300 files in 10 folders: source lists, destination lists, lookups, uploads, times: whole %v, split %v", name, whole, split)
		want := whole
		// The last pass lists the destination as a second copy would.
		want[0], want[1] = 2*whole[0], whole[1]+got[0][1][1]
		if split != want {
			t.Errorf("%s: %v, want %v", name, split, want)
		}
	}
}
