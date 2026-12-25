package operations

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/rclone/rclone/fs"
)

func TestReadSizesListsEachFolderOnce(t *testing.T) {
	root := t.TempDir()
	p := Plan{V: PlanVersion}
	for i := range 25 {
		for _, name := range []string{"a", "b"} {
			writeAt(t, filepath.Join(root, fmt.Sprint(i), name), "12345", oldTime)
		}
	}
	f, remote := newFaulty(t, filepath.ToSlash(root))
	add := func(op, src string, rename bool) {
		p.Steps = append(p.Steps, Step{Op: op, Src: remote, SrcRemote: src, Dst: t.TempDir(), DstRemote: "x", Rename: rename})
	}
	for i := range 25 {
		add(OpCopyFile, fmt.Sprint(i)+"/a", false)
		add(OpMoveFile, fmt.Sprint(i)+"/b", false)
	}
	// Neither of these needs a size.
	add(OpDeleteFile, "other/c", false)
	add(OpMoveFile, "renamed/c", true)
	b := NewBoard(p)
	found := 0
	ReadSizes(context.Background(), p, b, func() { found++ })
	if n := f.calls.list.Load(); n != maxSizeListings || found != maxSizeListings {
		t.Fatalf("%d listings and %d found, want %d", n, found, maxSizeListings)
	}
	if n := f.calls.newObject.Load(); n != 0 {
		t.Fatalf("%d files looked up one by one", n)
	}
	c := b.Counts()
	if c.WaitingBytes != 2*5*maxSizeListings || c.SizesKnown {
		t.Fatalf("%+v", c)
	}
	// The ones left over are listed by a later call, and what has a size isn't listed again.
	ReadSizes(context.Background(), p, b, func() {})
	if n := f.calls.list.Load(); n != 25 {
		t.Fatalf("%d listings in all, want 25", n)
	}
}

func TestReadSizesLeavesAFailedFolderUnknown(t *testing.T) {
	root := t.TempDir()
	writeAt(t, filepath.Join(root, "ok", "a"), "12345", oldTime)
	writeAt(t, filepath.Join(root, "bad", "a"), "12345", oldTime)
	f, remote := newFaulty(t, filepath.ToSlash(root))
	f.onList = func(_ context.Context, dir string, entries fs.DirEntries) (fs.DirEntries, error) {
		if dir == "bad" {
			return nil, errors.New("no")
		}
		return entries, nil
	}
	p := Plan{V: PlanVersion}
	for _, dir := range []string{"bad", "ok"} {
		p.Steps = append(p.Steps, Step{Op: OpCopyFile, Src: remote, SrcRemote: dir + "/a", Dst: root, DstRemote: "x"})
	}
	b := NewBoard(p)
	ReadSizes(context.Background(), p, b, func() {})
	items, _ := b.List(Filter{}, 0, 0)
	if items[0].Size != -1 || items[1].Size != 5 || items[0].State != ItemWaiting {
		t.Fatalf("%+v", items)
	}
}

func TestNotedFiles(t *testing.T) {
	r := NewRecord(Plan{Steps: []Step{{}}})
	for i := range maxNoted + 1 {
		r.note(fmt.Sprint(i), 1)
	}
	r.note("0", 2)
	r.Finished("1", "unknown")
	w := r.Waiting(map[string]bool{"2": true})
	if len(w.Files) != maxNoted-2 || !w.Over || w.Files[0] != (NotedFile{"0", 2}) || w.Files[1].Name != "3" {
		t.Fatalf("%d %v %v", len(w.Files), w.Over, w.Files[:2])
	}
}
