package operations

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rclone/rclone/fs/accounting"

	"github.com/rclone/rclone-ui/core/internal/testutil"
)

// rclone says when it has found all of a folder that runs whole, and its total is then the folder's.
func TestFoundAll(t *testing.T) {
	const files, size = 150, 100
	for _, op := range []string{OpMove, OpCopy} {
		t.Run(op, func(t *testing.T) {
			src, dst := t.TempDir(), ":memory:"+filepath.Base(filepath.Dir(t.TempDir()))
			content := []byte(strings.Repeat("x", size))
			for i := range files {
				if err := os.WriteFile(filepath.Join(src, fmt.Sprintf("%05d", i)), content, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			p := Plan{V: PlanVersion, Steps: []Step{
				{Op: op, Src: filepath.ToSlash(src), Dst: dst + "/a"},
				{Op: op, Src: filepath.ToSlash(t.TempDir()), Dst: dst + "/b"},
			}, Config: Options{"bwlimit_file": "1", "transfers": 1}, Concurrency: 2}
			rec, board := NewRecord(p), NewBoard(p)
			rec.CountApart(100)
			board.KeepFolders()
			ctx, cancel := context.WithCancel(accounting.WithStatsGroup(context.Background(), "found/"+op))
			done := make(chan error)
			go func() { done <- p.Run(ctx, "", rec, board) }()
			testutil.Eventually(t, 20*time.Second, "all found", func() bool { return rec.Found(0) && rec.Found(1) })
			for _, s := range rec.StepStats() {
				st, err := s.RemoteStats(true)
				if want := map[int]int64{0: files * size, 1: 0}[s.Step]; err != nil || st["totalBytes"] != want {
					t.Errorf("step %d: %v bytes, want %d", s.Step, st["totalBytes"], want)
				}
			}
			cancel()
			<-done
			rec.DropStats(context.Background())
		})
	}
}
