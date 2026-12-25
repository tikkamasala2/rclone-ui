package operations

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// linked is a folder to delete, full of links, beside what none of them may take with it.
type linked struct{ top, dir, folder string }

// The user's local options decide what rclone makes of a link: nothing, what it points to, or a
// file of its own.
var linkModes = []struct{ name, prefix string }{
	{"default", ""},
	{"copy_links", ":local,copy_links=true:"},
	{"links", ":local,links=true:"},
}

// Everything that makeLinked puts outside the folder.
var outside = []string{"outside/", "outside/keep.txt", "outside/sub/", "outside/sub/deep.txt", "victim/", "victim/sibling.txt"}

func symlink(t *testing.T, target, at string) {
	t.Helper()
	if err := os.Symlink(target, at); err != nil {
		t.Skip("no symlinks:", err)
	}
}

func makeLinked(t *testing.T) linked {
	t.Helper()
	top := filepath.ToSlash(t.TempDir())
	l := linked{top: top, dir: top + "/victim", folder: top + "/victim/folder"}
	for _, f := range []string{"outside/keep.txt", "outside/sub/deep.txt", "victim/sibling.txt", "victim/folder/f.txt", "victim/folder/sub/g.txt"} {
		write(t, top+"/"+f, "x")
	}
	symlink(t, "../../outside", l.folder+"/relative")
	symlink(t, top+"/outside", l.folder+"/absolute")
	symlink(t, top+"/outside/keep.txt", l.folder+"/file")
	symlink(t, "nowhere", l.folder+"/dangling")
	symlink(t, "..", l.folder+"/sub/parent")
	symlink(t, "../..", l.folder+"/sub/grandparent")
	return l
}

// survivors lists what is left outside the folder that is deleted.
func (l linked) survivors(t *testing.T) []string {
	t.Helper()
	return slices.DeleteFunc(left(t, l.top), func(p string) bool {
		return strings.HasPrefix(p, "victim/folder") || strings.HasPrefix(p, "victim/link")
	})
}

func isThere(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

func deletions(t *testing.T, prefix, p string) map[string]Plan {
	t.Helper()
	return map[string]Plan{
		"delete-folder": buildOf(t, func() (Plan, error) {
			return checkThenBuild(OperationDeleteFolder, FolderArgs{Path: prefix + p}, settings{}, nil)
		}),
		"delete-entries": entries(t, Entry{Path: prefix + p, IsDir: true}),
		"purge": buildOf(t, func() (Plan, error) {
			return checkThenBuild(OperationPurge, PurgeArgs{Sources: []string{prefix + p + "/"}}, settings{}, nil)
		}),
	}
}

func deletePage(t *testing.T, sources ...string) Plan {
	t.Helper()
	return buildOf(t, func() (Plan, error) {
		return checkThenBuild(OperationDelete, DeleteArgs{Sources: sources}, settings{}, nil)
	})
}

func ran(t *testing.T, p Plan) string {
	t.Helper()
	rec, err := runPlan(t, p)
	out := strings.Join(stepErrors(rec), "")
	if err != nil {
		out += err.Error()
	}
	return out
}

func TestPurgingAFolderWithLinks(t *testing.T) {
	for _, mode := range linkModes {
		for name := range deletions(t, "", "/x/y") {
			t.Run(mode.name+"/"+name, func(t *testing.T) {
				l := makeLinked(t)
				if got := ran(t, deletions(t, mode.prefix, l.folder)[name]); got != "" {
					t.Error(got)
				}
				if isThere(l.folder) {
					t.Errorf("left %q", left(t, l.folder))
				}
				if got := l.survivors(t); !slices.Equal(got, outside) {
					t.Errorf("survivors %q", got)
				}
			})
		}
	}
}

// What was selected as a folder may be a link by the time it is deleted.
func TestPurgingALink(t *testing.T) {
	for _, mode := range linkModes {
		for _, target := range []string{"../outside", "folder", ".", "..", "nowhere", "../outside/keep.txt"} {
			for name := range deletions(t, "", "/x/y") {
				t.Run(mode.name+"/"+name+"/"+strings.ReplaceAll(target, "/", "_"), func(t *testing.T) {
					l := makeLinked(t)
					before := left(t, l.top)
					symlink(t, target, l.dir+"/link")
					if got := ran(t, deletions(t, mode.prefix, l.dir+"/link")[name]); got != "" {
						t.Error(got)
					}
					if isThere(l.dir + "/link") {
						t.Error("the link is still there")
					}
					if got := left(t, l.top); !slices.Equal(got, before) {
						t.Errorf("left %q, want %q", got, before)
					}
				})
			}
		}
	}
}

func TestTheDeletePageFollowsNoLink(t *testing.T) {
	for _, mode := range linkModes {
		t.Run(mode.name, func(t *testing.T) {
			l := makeLinked(t)
			ran(t, deletePage(t, mode.prefix+l.folder+"/"))
			if got := l.survivors(t); !slices.Equal(got, outside) {
				t.Errorf("survivors %q", got)
			}
			if isThere(l.folder+"/f.txt") || isThere(l.folder+"/sub/g.txt") {
				t.Errorf("left %q", left(t, l.folder))
			}

			before := left(t, l.top)
			symlink(t, "../outside", l.dir+"/link")
			if got := ran(t, deletePage(t, mode.prefix+l.dir+"/link/")); got == "" {
				t.Error("deleting through a link did not fail")
			}
			if got := left(t, l.top); !slices.Equal(got, append([]string{}, sorted(append(before, "victim/link"))...)) {
				t.Errorf("left %q", got)
			}
		})
	}
}

func sorted(s []string) []string {
	slices.Sort(s)
	return s
}

func TestDeletingALinkToAFile(t *testing.T) {
	for _, mode := range linkModes {
		t.Run(mode.name, func(t *testing.T) {
			l := makeLinked(t)
			before := left(t, l.top)
			symlink(t, "../outside/keep.txt", l.dir+"/link")
			leaf := l.dir + "/link"
			if mode.name == "links" {
				leaf += ".rclonelink"
			}
			ran(t, entries(t, Entry{Path: mode.prefix + leaf}))
			ran(t, deletePage(t, mode.prefix+leaf))
			// A link that rclone can't see may stay.
			got := left(t, l.top)
			if i := slices.Index(got, "victim/link"); i >= 0 {
				got = slices.Delete(got, i, i+1)
			}
			if !slices.Equal(got, before) {
				t.Errorf("left %q, want %q", got, before)
			}
		})
	}
}

func TestADryPurgeRemovesNothing(t *testing.T) {
	l := makeLinked(t)
	symlink(t, "folder", l.dir+"/link")
	before := left(t, l.top)
	for _, p := range []string{l.folder, l.dir + "/link"} {
		if got := ran(t, deletions(t, "", p)["delete-folder"].WithDryRun()); got != "" {
			t.Error(got)
		}
	}
	if got := left(t, l.top); !slices.Equal(got, before) {
		t.Errorf("left %q", got)
	}
}
