package operations

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	rclonefs "github.com/rclone/rclone/fs"
)

type trouble struct {
	listDir    string // the folder whose listing fails, or "-" for none
	listSource bool
	listOnce   bool
	upload     map[string]bool // files whose upload fails
	setModTime string
	stall      time.Duration // the longest delay of a listing or an upload
	stop       time.Duration // when the job is stopped, or 0
}

func (x trouble) String() string {
	return fmt.Sprintf("list %q source %v once %v, uploads %v, times %q, stall %v, stop %v",
		x.listDir, x.listSource, x.listOnce, x.upload, x.setModTime, x.stall, x.stop)
}

func randomTrouble(r *rand.Rand, s scenario) trouble {
	x := trouble{listDir: "-", upload: map[string]bool{}}
	var folders, names []string
	folders = append(folders, "")
	for _, f := range s.src {
		if !strings.HasSuffix(f.path, "/") {
			names = append(names, f.path)
		}
		if d := path.Dir(f.path); d != "." {
			folders = append(folders, d)
		}
	}
	if r.IntN(3) == 0 {
		x.listDir, x.listSource, x.listOnce = pick(r, folders), r.IntN(3) == 0, r.IntN(2) == 0
	}
	if len(names) > 0 && r.IntN(3) == 0 {
		x.upload[pick(r, names)] = true
		x.upload[pick(r, names)] = true
	}
	if r.IntN(3) == 0 {
		x.setModTime = pick(r, []string{"fail", "cant", "cantWithoutDelete"})
	}
	if r.IntN(2) == 0 {
		x.stall = time.Duration(1+r.IntN(2000)) * time.Microsecond
	}
	if r.IntN(3) == 0 {
		x.stop = time.Duration(r.IntN(15000)) * time.Microsecond
	}
	return x
}

// runTroubled copies the folders of s through remotes that misbehave as x says.
func runTroubled(t *testing.T, s scenario, x trouble, split bool) (dir string, out outcomeOfRun, stopped bool) {
	t.Helper()
	dir, p := s.prepare(t)
	from, src := newFaulty(t, dir+"/src")
	to, dst := newFaulty(t, dir+"/dst")
	p.Steps[0].Src, p.Steps[0].Dst = src, dst
	// As the local disk does, so that a stopped upload leaves what was there.
	to.uploadsUnderAnotherName()
	to.setModTime = x.setModTime
	stall := func(ctx context.Context) {
		if x.stall > 0 {
			select {
			case <-time.After(rand.N(x.stall)):
			case <-ctx.Done():
			}
		}
	}
	broken := to
	if x.listSource {
		broken = from
	}
	failed := false
	lists := make(chan struct{}, 1)
	for _, f := range []*faulty{from, to} {
		f.onList = func(ctx context.Context, d string, entries rclonefs.DirEntries) (rclonefs.DirEntries, error) {
			stall(ctx)
			if f != broken || d != x.listDir {
				return entries, nil
			}
			lists <- struct{}{}
			defer func() { <-lists }()
			if x.listOnce && failed {
				return entries, nil
			}
			failed = true
			return nil, errors.New("the listing failed")
		}
	}
	to.onUpload = func(ctx context.Context, remote string) error {
		stall(ctx)
		if x.upload[remote] {
			return errors.New("the upload failed")
		}
		return ctx.Err()
	}
	b := NewBoard(p)
	b.noSplit = !split
	rec := NewRecord(p)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if x.stop > 0 {
		time.AfterFunc(x.stop, cancel)
	}
	r := startWith(t, ctx, p, b, rec)
	err := r.wait(t)
	out = outcomeOfRun{split: b.Split(), rec: rec, board: b, stats: r.stats, failed: err != nil}
	for _, s := range rec.Steps() {
		out.failed = out.failed || s.Err != nil || !s.Ended
	}
	return dir, out, ctx.Err() != nil
}

// sound checks what must hold whatever happens: the source is as it was, and each file at the
// destination is as it was or a whole copy of the source's.
func sound(t *testing.T, dir string, s scenario, x trouble, stopped bool, what string) {
	t.Helper()
	source, first := map[string]string{}, map[string]string{}
	for _, f := range s.src {
		if f.link == "" && !strings.HasSuffix(f.path, "/") {
			source[f.path] = f.content
		}
	}
	for _, f := range s.dst {
		if !strings.HasSuffix(f.path, "/") {
			first[f.path] = f.content
		}
	}
	for name, content := range source {
		if got, err := os.ReadFile(filepath.Join(dir, "src", name)); err != nil || string(got) != content {
			t.Errorf("the source's %q changed\n%s", name, what)
		}
	}
	now := contents(t, filepath.Join(dir, "dst"))
	for name, content := range first {
		if _, ok := now[name]; !ok {
			// A backend that says it can only set a time by uploading again has its file
			// removed by rclone first. When that upload then fails or is stopped, CopyDir loses
			// the file too.
			if x.setModTime == "cantWithoutDelete" && (x.upload[name] || stopped) {
				continue
			}
			t.Errorf("%q is gone from the destination\n%s", name, what)
		} else if now[name] != content && now[name] != source[name] {
			t.Errorf("%q is %q at the destination\n%s", name, now[name], what)
		}
	}
	for name, content := range now {
		if _, ok := first[name]; !ok && content != source[name] {
			t.Errorf("%q is %q at the destination\n%s", name, content, what)
		}
	}
}

// The same scenarios as for the comparison of split and whole folders, through remotes that fail,
// stall and lose files' times, with the job stopped at random. Where nothing stops and every
// listing works, split and whole give the same files and the same verdict. Otherwise a split
// folder only ever differs by copying less, never by losing, changing or half writing a file, and
// it doesn't say that it succeeded while something is missing.
func TestSplitWithTroubleAndStop(t *testing.T) {
	n, seed := 300, uint64(5)
	if v, err := strconv.Atoi(os.Getenv("RCUI_TROUBLE_TREES")); err == nil {
		n = v
	}
	if v, err := strconv.ParseUint(os.Getenv("RCUI_TROUBLE_SEED"), 10, 64); err == nil {
		seed = v
	}
	var compared, troubled, split int
	for i := range n {
		r := rand.New(rand.NewPCG(seed, uint64(i)))
		s := randomScenario(r)
		s.step.Op, s.step.DeleteEmptySrcDirs, s.step.RemoveSrc = OpCopy, false, false
		s.links, s.extra, s.apart = "", false, false
		s.src = slices.DeleteFunc(s.src, func(f spec) bool {
			return f.link != "" || strings.HasPrefix(f.path, ".Trashes") || strings.HasPrefix(f.path, ".fseventsd")
		})
		delete(s.config, "metadata")
		x := randomTrouble(r, s)
		what := fmt.Sprintf("scenario %d of seed %d: %+v config %v filter %v\n%v\nsrc %+v\ndst %+v", i, seed, s.step, s.config, s.filter, x, s.src, s.dst)

		// The result without trouble.
		clean := x
		clean.listDir, clean.upload, clean.stall, clean.stop = "-", nil, 0, 0
		wantDir, wantOut, _ := runTroubled(t, s, clean, false)
		want := contents(t, wantDir+"/dst")

		dir, out, stopped := runTroubled(t, s, x, true)
		if out.split {
			split++
		}
		sound(t, dir, s, x, stopped, what)
		got := contents(t, dir+"/dst")
		if !out.failed && !wantOut.failed && x.upload != nil {
			if d := diff(want, got); d != "" {
				t.Errorf("success, but:\n%s\n%s\n%v", d, what, stepErrors(out.rec))
			}
		}
		if x.stop == 0 && x.listDir == "-" {
			compared++
			wholeDir, whole, _ := runTroubled(t, s, x, false)
			if d := diff(contents(t, wholeDir+"/dst"), got); d != "" {
				t.Errorf("destination:\n%s\n%s", d, what)
			}
			if whole.failed != out.failed {
				t.Errorf("failed: whole %v %v, split %v %v\n%s", whole.failed, stepErrors(whole.rec), out.failed, stepErrors(out.rec), what)
			}
		} else {
			troubled++
		}

		// Copying again, without trouble, finishes the job.
		_, src := newFaulty(t, dir+"/src")
		_, dst := newFaulty(t, dir+"/dst")
		step := s.step
		step.Src, step.Dst = src, dst
		again := runExpand(t, Plan{V: 1, Steps: []Step{step}, Config: s.config, Filter: s.filter}, true)
		sound(t, dir, s, x, stopped, what)
		if d := diff(want, contents(t, dir+"/dst")); d != "" && !again.failed && x.setModTime == "" {
			t.Errorf("after copying again:\n%s\n%s", d, what)
		}
		if t.Failed() {
			t.FailNow()
		}
	}
	t.Logf("%d scenarios: %d split, %d compared with whole folders, %d with a failed listing or a stop", n, split, compared, troubled)
}
