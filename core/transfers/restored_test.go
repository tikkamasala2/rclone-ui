package transfers

import (
	"encoding/csv"
	"strings"
	"testing"
	"time"

	"github.com/rclone/rclone-ui/core/internal/testutil"
	"github.com/rclone/rclone-ui/core/operations"
)

// When everything that is pending is paused, resuming the queue resumes it.
func TestResumeAll(t *testing.T) {
	f := newFixture(t)
	f.pause(true)
	p, dst := filePlan(t, "a", "b")
	st := f.plan(p)
	f.changed(Changed{Changed: 2})(f.s.Hold([]ItemRef{{st.ID, "0"}, {st.ID, "1"}}, true))
	f.pause(false)
	if q := f.s.Queue(); !q.Stalled {
		t.Fatalf("%+v", q)
	}
	if err := f.s.ResumeAll(); err != nil {
		t.Fatal(err)
	}
	if tr := f.wait(st.ID); tr.State != StateCompleted || len(present(dst, "a", "b")) != 2 {
		t.Fatal(tr.State)
	}
	// With something left to run, only the pause of the queue is lifted.
	f.pause(true)
	q, qdst := filePlan(t, "a", "b")
	next := f.plan(q)
	f.changed(Changed{Changed: 1})(f.s.Hold([]ItemRef{{next.ID, "0"}}, true))
	if f.s.Queue().Stalled {
		t.Fatal("stalled with a file waiting")
	}
	if err := f.s.ResumeAll(); err != nil {
		t.Fatal(err)
	}
	testutil.Eventually(t, 10*time.Second, "b copied", func() bool { return len(present(qdst, "b")) == 1 })
	if len(present(qdst, "a")) != 0 || f.s.Queue().Paused {
		t.Fatal("the held file was resumed")
	}
}

// What comes back says how many items the user had paused, counts what was finished before, and
// exports with sizes and plain paths.
func TestRestoredSaysWhatItKnows(t *testing.T) {
	f := newFixture(t)
	p, src, _ := folderPlan(t, "x")
	_ = p
	plan, _ := filePlan(t, "a", "b", "c", "d")
	for i := range plan.Steps {
		plan.Steps[i].Src = ":local:" + plan.Steps[i].Src
		plan.Steps[i].Dst = ":local,no_clone=true:" + plan.Steps[i].Dst
	}
	_ = src
	plan.Config = operations.Options{"bwlimit_file": "100", "transfers": "1"}
	plan.Concurrency = 2
	// The first file goes at once, and the others take long enough to be left over.
	writeFile(t, strings.TrimPrefix(plan.Steps[0].Src, ":local:")+"/a", 1)
	for _, name := range []string{"b", "c", "d"} {
		writeFile(t, strings.TrimPrefix(plan.Steps[0].Src, ":local:")+"/"+name, 2000)
	}
	f.pause(true)
	st := f.plan(plan)
	f.changed(Changed{Changed: 1})(f.s.Hold([]ItemRef{{st.ID, "3"}}, true))
	f.pause(false)
	testutil.Eventually(t, 10*time.Second, "the first copied", func() bool {
		g := f.s.Pending(PendingQuery{}).Groups
		return len(g) == 1 && g[0].Done == 1
	})
	f.s.Shutdown(f.ctx, false)
	f.restart()
	testutil.Eventually(t, 10*time.Second, "the sizes", func() bool {
		items := f.s.Pending(PendingQuery{}).Items
		return len(items) == 3 && items[0].Size >= 0 && items[1].Size >= 0 && items[2].Size >= 0
	})
	g := f.s.Pending(PendingQuery{}).Groups[0]
	if g.Done != 1 || g.Total != 4 || g.OwnHeld != 1 {
		t.Errorf("done %d of %d, %d paused by the user", g.Done, g.Total, g.OwnHeld)
	}
	out, err := f.s.ExportPending()
	if err != nil {
		t.Fatal(err)
	}
	rows, err := csv.NewReader(strings.NewReader(out.Text)).ReadAll()
	if err != nil || len(rows) != 4 {
		t.Fatal(rows, err)
	}
	for _, row := range rows[1:] {
		if strings.HasPrefix(row[2], ":local") || strings.HasPrefix(row[3], ":local") || row[4] != "2000" {
			t.Errorf("%q", row)
		}
	}
}
