package transfers

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/rclone/rclone-ui/core/internal/testutil"
	"github.com/rclone/rclone-ui/core/operations"
)

// Three folders that hold files of the same names are moved at once. rclone's own count of the
// transferred files misses some of them, and the folders are no files.
func TestMovedFilesAreCounted(t *testing.T) {
	f := newFixture(t)
	st := f.plan(moveOf(t, 3, 40<<10, "20K", func(_, file int) string { return strconv.Itoa(file) }), moving,
		func(s *Spec) { s.Sources = []string{"/a", "/b", "/c"} })
	var most int64
	testutil.Eventually(t, 30*time.Second, "the end", func() bool {
		if live, ok := f.s.Live()[st.ID]; ok {
			if live.TotalFiles != 0 || live.Files < most || live.Files > 9 {
				t.Errorf("%d of %d files, after %d", live.Files, live.TotalFiles, most)
			}
			most = live.Files
		}
		return f.get(st.ID).EndedAt != nil
	})
	if got := f.get(st.ID); got.State != StateCompleted || max(got.Stats.Transfers, got.Stats.Renames) != 9 {
		t.Fatalf("%s %+v", got.State, got.Stats)
	}
	files, err := f.s.Files(f.ctx, st.ID, FilesQuery{Outcome: OutcomeTransferred})
	if err != nil || files.Total != 9 || len(files.Items) != 9 || files.Capped {
		t.Fatalf("%d of %d rows, %v", len(files.Items), files.Total, err)
	}
	for _, it := range files.Items {
		if it.What != "transferring" {
			t.Errorf("%+v", it)
		}
	}
	page, err := f.s.History(f.ctx, HistoryQuery{View: ViewOperations})
	if err != nil || len(page.Items) != 1 || page.Items[0].Files != 9 {
		t.Fatalf("%+v %v", page.Items, err)
	}
}

// Rows of a move that were stored before keep the source deletes of files that were already at
// the destination, and a page never ends early for the ones that it leaves out.
func TestRowsOfAMove(t *testing.T) {
	f := newFixture(t)
	f.seed("1-move", 1, map[string]any{"operation": "move"})
	f.seed("2-sync", 2, map[string]any{"operation": "sync"})
	for _, id := range []string{"1-move", "2-sync"} {
		for i := range maxKept / 2 {
			f.file(id, "transferred", ":local:/a", strconv.Itoa(i))
			f.file(id, "transferred", "", strconv.Itoa(i), "what", "deleting")
		}
		f.file(id, "transferred", "", "there already", "what", "deleting")
	}
	for id, want := range map[string]int{"1-move": maxKept/2 + 1, "2-sync": maxKept + 1} {
		n, before := 0, ""
		for {
			page, err := f.s.Files(f.ctx, id, FilesQuery{Outcome: OutcomeTransferred, Before: before})
			if err != nil || page.Total != want || !page.Capped {
				t.Fatalf("%s: total %d, capped %v, %v", id, page.Total, page.Capped, err)
			}
			n += len(page.Items)
			if !page.More {
				break
			}
			before = page.Items[len(page.Items)-1].Cursor
		}
		if n != want {
			t.Errorf("%s: %d rows, want %d", id, n, want)
		}
	}
	// Without stored counters, History's operations view counts the same rows.
	history, err := f.s.History(f.ctx, HistoryQuery{View: ViewOperations})
	if err != nil || len(history.Items) != 2 {
		t.Fatalf("%+v %v", history.Items, err)
	}
	for _, it := range history.Items {
		if want := map[string]int64{"1-move": maxKept/2 + 1, "2-sync": maxKept + 1}[it.Transfer]; int64(it.Files) != want {
			t.Errorf("%s: %d files, want %d", it.Transfer, it.Files, want)
		}
	}
}

// Two copied folders hold files of the same names, of which rclone counts one. A file that is at
// the destination already, with another time, is compared and not copied.
func TestCopiedFilesOfTheSameNameAreCounted(t *testing.T) {
	f := newFixture(t)
	p, dst := planOf(), filepath.ToSlash(t.TempDir())
	for d := range 2 {
		src := filepath.ToSlash(t.TempDir())
		for i := range 3 {
			writeFile(t, filepath.Join(src, strconv.Itoa(i)), 100<<10)
		}
		if d == 0 {
			there := filepath.Join(dst, "0", "0")
			writeFile(t, there, 100<<10)
			if err := os.Chtimes(there, time.Unix(1, 0), time.Unix(1, 0)); err != nil {
				t.Fatal(err)
			}
		}
		p.Steps = append(p.Steps, operations.Step{Op: operations.OpCopy, Src: src,
			Dst: fmt.Sprintf(":local,no_clone=true:%s/%d", dst, d)})
	}
	p.Config = operations.Options{"bwlimit_file": "100K", "transfers": 6}
	p.Concurrency = 6
	st := f.plan(p)
	got := f.wait(st.ID)
	if got.State != StateCompleted || got.Stats.Transfers != 5 {
		t.Fatalf("%s %+v", got.State, got.Stats)
	}
	page, err := f.s.History(f.ctx, HistoryQuery{View: ViewOperations})
	if err != nil || len(page.Items) != 1 || page.Items[0].Files != 5 {
		t.Fatalf("%+v %v", page.Items, err)
	}
}
