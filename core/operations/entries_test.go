package operations

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

// left lists what is under dir: files, and folders with a trailing slash. Links aren't followed.
func left(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == dir {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if d.IsDir() {
			rel += "/"
		}
		out = append(out, filepath.ToSlash(rel))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func entries(t *testing.T, items ...Entry) Plan {
	t.Helper()
	return buildOf(t, func() (Plan, error) {
		return checkThenBuild(OperationDeleteEntries, EntriesArgs{Items: items}, settings{}, nil)
	})
}

func TestDeleteEntries(t *testing.T) {
	dir := filepath.ToSlash(t.TempDir())
	for _, f := range []string{
		"a.txt", "a.txt.bak", "keep.txt", "[1].txt", "1.txt", "*.log", "x.log", "it's {é}.txt",
		"photos/.hidden", "photos/sub/b.jpg", "photos2/c.jpg", "photos.zip",
		"docs/drop.md", "docs/keep.md",
	} {
		write(t, dir+"/"+f, "x")
	}
	for _, d := range []string{"empty", "photos/sub/deeper"} {
		if err := os.MkdirAll(dir+"/"+d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	p := entries(t,
		Entry{Path: dir + "/a.txt"}, Entry{Path: dir + "/a.txt"}, Entry{Path: dir + "/[1].txt"},
		Entry{Path: dir + "/*.log"}, Entry{Path: dir + "/it's {é}.txt"},
		Entry{Path: dir + "/photos/sub/b.jpg"}, // inside a selected folder
		Entry{Path: dir + "/photos", IsDir: true}, Entry{Path: dir + "/empty", IsDir: true},
		Entry{Path: dir + "/docs/drop.md"},
	)
	if len(p.Steps) != 7 || len(p.Filter) != 0 {
		t.Fatalf("plan %+v", p)
	}
	rec, err := runPlan(t, p)
	if err != nil || slices.ContainsFunc(stepErrors(rec), func(e string) bool { return e != "" }) {
		t.Fatalf("%v %q", err, stepErrors(rec))
	}
	want := []string{"1.txt", "a.txt.bak", "docs/", "docs/keep.md", "keep.txt", "photos.zip", "photos2/", "photos2/c.jpg", "x.log"}
	if got := left(t, dir); !slices.Equal(got, want) {
		t.Errorf("left %q, want %q", got, want)
	}
}

// A selection outlives the listing it was made in, so an entry can have changed since.
func TestDeleteEntriesThatChanged(t *testing.T) {
	dir := filepath.ToSlash(t.TempDir())
	write(t, dir+"/nowfile", "x")
	write(t, dir+"/nowfolder/in.txt", "x")
	write(t, dir+"/other.txt", "x")
	rec, _ := runPlan(t, entries(t,
		Entry{Path: dir + "/nowfile", IsDir: true}, Entry{Path: dir + "/nowfolder"},
		Entry{Path: dir + "/gone.txt"}, Entry{Path: dir + "/gone", IsDir: true}, Entry{Path: dir + "/other.txt"},
	))
	errs := stepErrors(rec)
	if errs[0] == "" || errs[1] == "" || errs[2] == "" || errs[3] == "" || errs[4] != "" {
		t.Errorf("errors %q", errs)
	}
	if got, want := left(t, dir), []string{"nowfile", "nowfolder/", "nowfolder/in.txt"}; !slices.Equal(got, want) {
		t.Errorf("left %q, want %q", got, want)
	}
}

func TestDeleteEntriesDoesNotFollowLinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("making a link needs a privilege")
	}
	dir, outside := filepath.ToSlash(t.TempDir()), filepath.ToSlash(t.TempDir())
	write(t, outside+"/precious.txt", "x")
	write(t, dir+"/sel/a.txt", "x")
	if err := os.Symlink(outside, dir+"/sel/link"); err != nil {
		t.Fatal(err)
	}
	rec, _ := runPlan(t, entries(t, Entry{Path: dir + "/sel", IsDir: true}))
	t.Logf("step errors %q, left %q", stepErrors(rec), left(t, dir))
	if !exists(outside + "/precious.txt") {
		t.Error("a file outside the selection was deleted through a link")
	}
}

func TestDeleteEntriesRefuses(t *testing.T) {
	for _, items := range [][]Entry{
		nil,
		{{Path: ""}},
		{{Path: "gdrive:", IsDir: true}},
		{{Path: "/", IsDir: true}},
		{{Path: "gdrive:ok"}, {Path: "gdrive:a/..", IsDir: true}},
		{{Path: "gdrive:.", IsDir: true}},
	} {
		if p, err := checkThenBuild(OperationDeleteEntries, EntriesArgs{Items: items}, settings{}, nil); err == nil {
			t.Errorf("%+v: built %+v", items, p)
		}
	}
}
