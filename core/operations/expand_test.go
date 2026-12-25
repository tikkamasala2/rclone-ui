package operations

import (
	"context"
	"crypto/md5"
	"fmt"
	"io"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	rclonefs "github.com/rclone/rclone/fs"
	"github.com/rclone/rclone/fs/accounting"
	"github.com/rclone/rclone/fs/cache"
	"github.com/rclone/rclone/fs/object"
	"github.com/rclone/rclone/fs/walk"

	"github.com/rclone/rclone-ui/core/rclone"
)

var runs atomic.Int64

type outcomeOfRun struct {
	split  bool
	failed bool // a step ended with an error
	stats  *accounting.StatsInfo
	rec    *Record
	board  *Board
}

// runExpand runs p, split or not, and waits for it.
func runExpand(t *testing.T, p Plan, split bool, before ...func(*Board)) outcomeOfRun {
	t.Helper()
	b := NewBoard(p)
	b.noSplit = !split
	for _, fn := range before {
		fn(b)
	}
	rec := NewRecord(p)
	group := "test/expand/" + strconv.FormatInt(runs.Add(1), 10)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	t.Cleanup(func() { rclone.DeleteGroup(context.Background(), group) })
	// The app makes the group before the job starts: rclone makes two when two goroutines ask at once.
	stats := accounting.StatsGroup(ctx, group)
	_, err := rclone.Run(ctx, rclone.CallOpts{Group: group}, func(ctx context.Context) error {
		return p.Run(ctx, "", rec, b)
	})
	if ctx.Err() != nil {
		t.Fatal("the plan did not end")
	}
	out := outcomeOfRun{split: b.Split(), rec: rec, board: b, stats: stats}
	for _, s := range rec.Steps() {
		out.failed = out.failed || s.Err != nil
	}
	out.failed = out.failed || err != nil
	return out
}

var (
	oldTime = time.Date(2020, 3, 4, 5, 6, 7, 0, time.UTC)
	dstTime = time.Date(2021, 3, 4, 5, 6, 7, 0, time.UTC)
)

// tree describes the files and folders of a local folder. A folder's time is "now" when it was
// written during the test.
func tree(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) && p == root {
				return nil
			}
			return err
		}
		rel, _ := filepath.Rel(root, p)
		if rel == "." {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		stamp := info.ModTime().UTC().Truncate(time.Second).Format(time.RFC3339)
		if time.Since(info.ModTime()) < time.Hour {
			stamp = "now"
		}
		switch {
		case d.IsDir():
			out[rel+"/"] = fmt.Sprintf("%s %v", stamp, info.Mode().Perm())
		case d.Type()&fs.ModeSymlink != 0:
			to, err := os.Readlink(p)
			if err != nil {
				return err
			}
			out[rel] = "link " + to
		default:
			content, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			out[rel] = fmt.Sprintf("%x %s %v", md5.Sum(content), stamp, info.Mode().Perm())
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// stored describes the objects of a remote.
func stored(t *testing.T, remote string) map[string]string {
	t.Helper()
	out := map[string]string{}
	ctx := context.Background()
	f, err := cache.Get(ctx, remote)
	if err != nil {
		t.Fatal(err)
	}
	err = walk.ListR(ctx, f, "", true, -1, walk.ListObjects, func(entries rclonefs.DirEntries) error {
		for _, e := range entries {
			o := e.(rclonefs.Object)
			in, err := o.Open(ctx)
			if err != nil {
				return err
			}
			content, err := io.ReadAll(in)
			_ = in.Close()
			if err != nil {
				return err
			}
			out[o.Remote()] = fmt.Sprintf("%x %s", md5.Sum(content), o.ModTime(ctx).UTC().Truncate(time.Second).Format(time.RFC3339))
		}
		return nil
	})
	if err != nil && !strings.Contains(err.Error(), "directory not found") {
		t.Fatal(err)
	}
	return out
}

func diff(a, b map[string]string) string {
	var lines []string
	for k, v := range a {
		if b[k] != v {
			lines = append(lines, fmt.Sprintf("  %q: whole %q, split %q", k, v, b[k]))
		}
	}
	for k, v := range b {
		if _, ok := a[k]; !ok {
			lines = append(lines, fmt.Sprintf("  %q: whole has none, split %q", k, v))
		}
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}

type spec struct {
	path    string // ends in / for a folder
	content string
	mod     time.Time
	link    string
	mode    os.FileMode // 0 for the default
}

func put(t *testing.T, root string, files []spec, folderTime time.Time) {
	t.Helper()
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	var dirs []string
	for _, f := range files {
		p := filepath.Join(root, filepath.FromSlash(f.path))
		if strings.HasSuffix(f.path, "/") {
			if err := os.MkdirAll(p, 0o700); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if f.link != "" {
			if err := os.Symlink(f.link, p); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.WriteFile(p, []byte(f.content), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, f.mod, f.mod); err != nil {
			t.Fatal(err)
		}
		if f.mode != 0 {
			if err := os.Chmod(p, f.mode); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, f := range files {
		if strings.HasSuffix(f.path, "/") && f.mode != 0 {
			if err := os.Chmod(filepath.Join(root, filepath.FromSlash(f.path)), f.mode); err != nil {
				t.Fatal(err)
			}
		}
	}
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			dirs = append(dirs, p)
		}
		return nil
	})
	slices.Reverse(dirs)
	for _, d := range dirs {
		if err := os.Chtimes(d, folderTime, folderTime); err != nil {
			t.Fatal(err)
		}
	}
}

var oddNames = []string{
	"a.txt", "b.jpg", "c.log", "plain", "with space.txt", " lead", "trail ", "[x].txt", "{y}.txt",
	"s*tar.txt", "que?.txt", "ünï.txt", "日本.txt", "semi;hash#.txt", "-dash", "back\\slash", "{{re}}",
	"dot.", ".hidden", "a+b(1).txt", "nobackup", "x.tmp",
}

var folderNames = []string{"d", "e f", "[g]", "ü", "deep", ".cache", "h*"}

type scenario struct {
	src, dst []spec
	step     Step
	config   Options
	filter   Options
	// links is "", or the local backend's copy_links or links option for both folders.
	links string
	extra bool // a second folder and a file
	// apart gives the destination its own remote, so that a move can't be one call.
	apart bool
}

func pick[T any](r *rand.Rand, s []T) T { return s[r.IntN(len(s))] }

// randomScenario makes a source and a destination that share some files, equal or not, and the
// options of a copy or a move between them.
func randomScenario(r *rand.Rand) scenario {
	var s scenario
	folders := []string{""}
	for range r.IntN(6) {
		parent := pick(r, folders)
		folders = append(folders, parent+pick(r, folderNames)+"/")
	}
	used := map[string]bool{}
	for _, f := range folders[1:] {
		if r.IntN(3) == 0 {
			s.src = append(s.src, spec{path: f, mode: pick(r, []os.FileMode{0, 0o750, 0o711})})
		}
		if r.IntN(5) == 0 {
			s.dst = append(s.dst, spec{path: f})
		}
	}
	for range r.IntN(25) {
		p := pick(r, folders) + pick(r, oddNames)
		if used[strings.ToLower(p)] {
			continue
		}
		used[strings.ToLower(p)] = true
		content := strings.Repeat("x", r.IntN(4)) + strconv.Itoa(r.IntN(1000))
		src := spec{path: p, content: content, mod: oldTime.Add(time.Duration(r.IntN(100)) * time.Second)}
		src.mode = pick(r, []os.FileMode{0, 0o640, 0o755, 0o604})
		s.src = append(s.src, src)
		dst := src
		switch r.IntN(10) {
		case 0, 1, 2, 3:
			continue // missing in the destination
		case 4: // equal
		case 5:
			dst.mod = dst.mod.Add(time.Hour) // newer, same content
		case 6:
			dst.mod = dst.mod.Add(-time.Hour)
		case 7:
			dst.content = strings.Repeat("y", len(content)) // same size
		case 8:
			dst.content, dst.mod = content+"longer", dstTime
		case 9:
			dst.content = strings.Repeat("z", len(content))
			dst.mod = src.mod
		}
		s.dst = append(s.dst, dst)
	}
	if r.IntN(3) == 0 {
		s.dst = append(s.dst, spec{path: pick(r, folders) + "only-there", content: "o", mod: dstTime})
	}
	if r.IntN(4) == 0 {
		s.src = append(s.src, spec{path: pick(r, folders) + "a-link", link: "nowhere"})
	}
	s.step = Step{Op: OpCopy, CreateEmptySrcDirs: r.IntN(2) == 0}
	// A moved folder runs whole.
	if r.IntN(10) == 0 {
		s.step.Op = OpMove
		s.step.DeleteEmptySrcDirs = r.IntN(2) == 0
		s.step.RemoveSrc = r.IntN(3) == 0
	}
	s.config, s.filter = Options{}, Options{}
	option := func(n int, name, value string) {
		if r.IntN(n) == 0 {
			s.config[name] = value
		}
	}
	option(8, "ignore_existing", "true")
	option(8, "ignore_times", "true")
	option(8, "ignore_size", "true")
	option(8, "size_only", "true")
	option(6, "checksum", "true")
	option(6, "update", "true")
	// With metadata, a folder of a local disk isn't split.
	option(12, "metadata", "true")
	option(8, "no_update_modtime", "true")
	option(8, "no_update_dir_modtime", "true")
	option(8, "fast_list", "true")
	option(8, "modify_window", "2h")
	option(4, "transfers", "1")
	option(4, "checkers", "1")
	switch r.IntN(10) {
	case 0:
		s.filter["include"] = "*.txt"
	case 1:
		s.filter["exclude"] = "*.tmp"
	case 2:
		s.filter["exclude"] = []any{"deep/**", "a.txt"}
	case 3:
		s.filter["max_size"] = "4B"
	case 4:
		s.filter["exclude_if_present"] = []any{"nobackup"}
	case 5:
		s.filter["filter"] = []any{"+ d/**", "- *.jpg"}
	case 6:
		s.filter["include"] = "d/**"
		s.filter["ignore_case"] = "true"
	}
	if r.IntN(3) == 0 {
		// Links to a file and a folder outside the source, and one that leads nowhere.
		s.src = append(s.src, spec{path: pick(r, folders) + "to-file", link: "OUT/f"},
			spec{path: pick(r, folders) + "to-folder", link: "OUT/d"})
		s.links = pick(r, []string{"", "copy_links", "links", "skip_links"})
	}
	// The system folders of a drive are left out.
	if r.IntN(8) == 0 {
		s.src = append(s.src, spec{path: ".Trashes/junk", content: "j", mod: oldTime},
			spec{path: ".fseventsd/x", content: "j", mod: oldTime})
	}
	s.apart = r.IntN(2) == 0
	// Other steps in the same plan.
	s.extra = r.IntN(6) == 0
	return s
}

// prepare writes the scenario's two folders under a new folder.
func (s scenario) prepare(t *testing.T) (dir string, p Plan) {
	t.Helper()
	dir = filepath.ToSlash(t.TempDir())
	put(t, dir+"/outside", []spec{{path: "f", content: "outside", mod: oldTime}, {path: "d/g", content: "g", mod: oldTime}}, oldTime)
	files := slices.Clone(s.src)
	for i := range files {
		files[i].link = strings.Replace(files[i].link, "OUT", dir+"/outside", 1)
	}
	put(t, dir+"/src", files, oldTime)
	put(t, dir+"/dst", s.dst, dstTime)
	step := s.step
	step.Src, step.Dst = dir+"/src", dir+"/dst"
	if s.links != "" {
		step.Src, step.Dst = ":local,"+s.links+":"+step.Src, ":local,"+s.links+":"+step.Dst
	}
	if s.apart && s.links == "" {
		step.Dst = ":local,no_check_updated:" + step.Dst
	}
	p = Plan{V: 1, Steps: []Step{step}, Config: s.config, Filter: s.filter}
	if s.extra {
		put(t, dir+"/more", []spec{{path: "one", content: "1", mod: oldTime}, {path: "sub/two", content: "22", mod: oldTime}}, oldTime)
		other := s.step
		other.Src, other.Dst = dir+"/more", dir+"/dst-more"
		write(t, dir+"/single", "s")
		if err := os.Chtimes(dir+"/single", oldTime, oldTime); err != nil {
			t.Fatal(err)
		}
		p.Steps = append(p.Steps, other, Step{Op: OpCopyFile, Src: dir, SrcRemote: "single", Dst: dir + "/dst-single", DstRemote: "single"})
	}
	return dir, p
}

func compare(t *testing.T, s scenario) (split bool) {
	t.Helper()
	wholeDir, whole := s.prepare(t)
	splitDir, p := s.prepare(t)
	a := runExpand(t, whole, false)
	b := runExpand(t, p, true)
	what := func() string {
		return fmt.Sprintf("%+v config %v filter %v\nsrc %+v\ndst %+v", s.step, s.config, s.filter, s.src, s.dst)
	}
	for _, side := range []string{"src", "dst", "outside", "more", "dst-more", "dst-single"} {
		want, got := tree(t, wholeDir+"/"+side), tree(t, splitDir+"/"+side)
		for _, m := range []struct {
			tree map[string]string
			dir  string
		}{{want, wholeDir}, {got, splitDir}} {
			for name, v := range m.tree {
				m.tree[name] = strings.ReplaceAll(v, m.dir, "DIR")
			}
		}
		if d := diff(want, got); d != "" {
			t.Errorf("%s differs:\n%s\n%s", side, d, what())
		}
	}
	if a.failed != b.failed {
		t.Errorf("failed: whole %v (%v), split %v (%v)\n%s", a.failed, stepErrors(a.rec), b.failed, stepErrors(b.rec), what())
	}
	if a.stats.GetTransfers() != b.stats.GetTransfers() || a.stats.GetDeletes() != b.stats.GetDeletes() {
		t.Errorf("transfers %d and deletes %d whole, %d and %d split\n%s", a.stats.GetTransfers(), a.stats.GetDeletes(),
			b.stats.GetTransfers(), b.stats.GetDeletes(), what())
	}
	return b.split
}

func TestSplitMatchesWholeOnRandomTrees(t *testing.T) {
	n, seed := 300, uint64(1)
	if v, err := strconv.Atoi(os.Getenv("RCUI_SPLIT_TREES")); err == nil {
		n = v
	}
	if v, err := strconv.ParseUint(os.Getenv("RCUI_SPLIT_SEED"), 10, 64); err == nil {
		seed = v
	}
	split := 0
	copies := 0
	for i := range n {
		r := rand.New(rand.NewPCG(seed, uint64(i)))
		s := randomScenario(r)
		if s.step.Op == OpCopy {
			copies++
		}
		wasSplit := compare(t, s)
		if wasSplit && s.step.Op == OpMove && !s.extra {
			t.Errorf("a move was split")
		}
		if wasSplit {
			split++
		}
		if t.Failed() {
			t.Fatalf("scenario %d of seed %d", i, seed)
		}
	}
	if split < copies*7/10 {
		t.Errorf("only %d of %d were split", split, n)
	}
}

func TestSplitMatchesWholeToAndFromMemory(t *testing.T) {
	ctx := context.Background()
	for i := range 80 {
		r := rand.New(rand.NewPCG(7, uint64(i)))
		s := randomScenario(r)
		toMemory := i%2 == 0
		results := [2]map[string]string{}
		sources := [2]map[string]string{}
		var failed [2]bool
		for k, split := range []bool{false, true} {
			bucket := fmt.Sprintf(":memory:split%d-%d-%d/root", runs.Add(1), i, k)
			local := filepath.ToSlash(t.TempDir())
			files := s.src
			if !toMemory {
				files = s.dst
			}
			put(t, local, files, oldTime)
			// The objects of the other side, which is in memory.
			there := s.dst
			if !toMemory {
				there = s.src
			}
			f, err := cache.Get(ctx, bucket)
			if err != nil {
				t.Fatal(err)
			}
			for _, file := range there {
				if strings.HasSuffix(file.path, "/") || file.link != "" {
					continue
				}
				info := object.NewStaticObjectInfo(file.path, file.mod, int64(len(file.content)), true, nil, nil)
				if _, err := f.Put(ctx, strings.NewReader(file.content), info); err != nil {
					t.Fatal(err)
				}
			}
			step := s.step
			step.Src, step.Dst = local, bucket
			if !toMemory {
				step.Src, step.Dst = bucket, local
			}
			out := runExpand(t, Plan{V: 1, Steps: []Step{step}, Config: s.config, Filter: s.filter}, split)
			failed[k] = out.failed
			if toMemory {
				results[k], sources[k] = stored(t, bucket), tree(t, local)
			} else {
				results[k], sources[k] = tree(t, local), stored(t, bucket)
			}
		}
		what := fmt.Sprintf("scenario %d, to memory %v: %+v config %v filter %v\nsrc %+v\ndst %+v",
			i, toMemory, s.step, s.config, s.filter, s.src, s.dst)
		if d := diff(results[0], results[1]); d != "" {
			t.Errorf("destination differs:\n%s\n%s", d, what)
		}
		if d := diff(sources[0], sources[1]); d != "" {
			t.Errorf("source differs:\n%s\n%s", d, what)
		}
		if failed[0] != failed[1] {
			t.Errorf("failed: whole %v split %v\n%s", failed[0], failed[1], what)
		}
		if t.Failed() {
			return
		}
	}
}

// The same, with every file looked up again before its transfer, as after a long wait.
func TestSplitMatchesWholeWhenLookingAgain(t *testing.T) {
	was := staleAfter
	staleAfter = -time.Minute
	defer func() { staleAfter = was }()
	for i := range 300 {
		if compare(t, randomScenario(rand.New(rand.NewPCG(11, uint64(i))))); t.Failed() {
			t.Fatalf("scenario %d", i)
		}
	}
}
