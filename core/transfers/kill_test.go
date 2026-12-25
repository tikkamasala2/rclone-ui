package transfers

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rclone/rclone-ui/core/bus"
	"github.com/rclone/rclone-ui/core/db"
	"github.com/rclone/rclone-ui/core/internal/syncx"
	"github.com/rclone/rclone-ui/core/operations"
)

const killEnv = "RCUI_TEST_KILL"

func killPlan(dir string) *operations.Plan {
	return planOf(operations.Step{Op: operations.OpCopy, Src: dir + "/src", Dst: ":local,no_clone=true:" + dir + "/dst"})
}

func killService(t *testing.T, dir string) (*Service, *db.DB) {
	t.Helper()
	d, err := db.Open(context.Background(), dir+"/app.db")
	if err != nil {
		t.Fatal(err)
	}
	b := bus.New()
	return New(Options{
		DB: d, Bus: b, Notifier: &notes{bus: b},
		Run: syncx.RunnerFunc(func(_ string, fn func(context.Context)) { go fn(context.Background()) }),
	}), d
}

// TestSplitKilledChild is the process that TestSplitAfterAKill kills.
func TestSplitKilledChild(t *testing.T) {
	dir := os.Getenv(killEnv)
	if dir == "" {
		t.Skip("run by TestSplitAfterAKill")
	}
	s, _ := killService(t, dir)
	p := killPlan(dir)
	p.Config = operations.Options{"bwlimit_file": "100K", "transfers": "1"}
	st, err := s.Start(context.Background(), Spec{Origin: page, Form: operations.Form{Operation: operations.OperationCopy}, Plan: p, noWait: true})
	if err != nil {
		t.Fatal(err)
	}
	for {
		time.Sleep(50 * time.Millisecond)
		done, _ := filepath.Glob(dir + "/dst/f?")
		if len(done) < 3 {
			continue
		}
		// The files are written to the ledger once a second.
		time.Sleep(1500 * time.Millisecond)
		fmt.Println("ready", st.ID)
		time.Sleep(time.Hour)
	}
}

// After a kill in the middle of a split folder, the next start says that the transfer was
// interrupted, and puts back what was left of it without running any of it. The source is whole,
// the files at the destination are, and History lists the ones that were recorded. Resuming takes
// the rest.
func TestSplitAfterAKill(t *testing.T) {
	dir := filepath.ToSlash(t.TempDir())
	for i := range 8 {
		writeFile(t, fmt.Sprintf("%s/src/f%d", dir, i), 100<<10)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestSplitKilledChild$", "-test.v")
	cmd.Env = append(os.Environ(), killEnv+"="+dir)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	id := ""
	for lines := bufio.NewScanner(out); lines.Scan(); {
		if rest, ok := strings.CutPrefix(lines.Text(), "ready "); ok {
			id = rest
			break
		}
	}
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	if id == "" {
		t.Fatal("the child didn't get going")
	}

	ctx := context.Background()
	s, _ := killService(t, dir)
	t.Cleanup(func() { s.Shutdown(ctx, false) })
	if err := s.Recover(ctx, 0); err != nil {
		t.Fatal(err)
	}
	tr, err := s.get(ctx, id)
	if err != nil || tr.State != StateInterrupted || tr.EndedAt == nil {
		t.Fatal(tr.State, err)
	}
	active, err := s.Active(ctx)
	if err != nil || len(active) != 1 || active[0].State != StateQueued || active[0].RetryOf != id {
		t.Fatal("not one waiting transfer", active, err)
	}
	time.Sleep(1500 * time.Millisecond)
	if g := s.Pending(PendingQuery{}).Groups; len(g) != 1 || !g[0].Restored || !g[0].WholeHeld || s.Queue().Running != 0 {
		t.Fatalf("%+v", g)
	}
	files, err := s.Files(ctx, id, FilesQuery{Outcome: OutcomeTransferred})
	if err != nil || files.Total < 3 {
		t.Fatal(files.Total, err)
	}
	history, err := s.History(ctx, HistoryQuery{})
	if err != nil || history.Total != files.Total {
		t.Fatal(history.Total, files.Total, err)
	}
	same := func(i int) bool {
		a, _ := os.ReadFile(fmt.Sprintf("%s/src/f%d", dir, i))
		b, err := os.ReadFile(fmt.Sprintf("%s/dst/f%d", dir, i))
		return err == nil && len(a) == 100<<10 && string(a) == string(b)
	}
	whole := 0
	for i := range 8 {
		if _, err := os.Stat(fmt.Sprintf("%s/dst/f%d", dir, i)); err != nil {
			continue
		}
		if !same(i) {
			t.Errorf("f%d is there in part", i)
		}
		whole++
	}
	again := Started{ID: active[0].ID}
	if _, err := s.Hold([]ItemRef{{Transfer: again.ID}}, false); err != nil {
		t.Fatal(err)
	}
	deadline, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	done, err := waitEnded(deadline, s, again.ID)
	if err != nil || done.State != StateCompleted || done.Stats.Transfers != int64(8-whole) {
		t.Fatal(done.State, done.Stats, whole, err)
	}
	for i := range 8 {
		if !same(i) {
			t.Errorf("f%d", i)
		}
	}
}
