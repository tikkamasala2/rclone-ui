package operations

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rclone/rclone/fs"

	"github.com/rclone/rclone-ui/core/internal/testutil"
)

// A folder that is skipped while it is listed ahead, and put back, is listed again.
func TestCutListingIsMadeAgain(t *testing.T) {
	steps := make([]Step, 3)
	remotes := make([]*faulty, 3)
	for i := range steps {
		src := t.TempDir()
		if err := os.WriteFile(filepath.Join(src, "a"), []byte("0123456789"), 0o600); err != nil {
			t.Fatal(err)
		}
		f, name := newFaulty(t, src)
		remotes[i], steps[i] = f, Step{Op: OpMove, Src: name, Dst: ":memory:cut"}
	}
	listing, cut := make(chan struct{}), make(chan struct{})
	// The first listing lasts until it is cut off.
	remotes[2].onList = func(ctx context.Context, _ string, entries fs.DirEntries) (fs.DirEntries, error) {
		if remotes[2].calls.list.Load() == 1 {
			close(listing)
			<-ctx.Done()
			close(cut)
			return nil, ctx.Err()
		}
		return entries, nil
	}
	p := Plan{V: PlanVersion, Steps: steps, Concurrency: 2}
	b := NewBoard(p)
	for range 2 {
		if _, ok := b.Next(context.Background()); !ok {
			t.Fatal("nothing to run")
		}
	}
	stop := p.sizeFolders(context.Background(), "cut", b)
	defer stop()
	select {
	case <-listing:
	case <-time.After(10 * time.Second):
		t.Fatal("not listed")
	}
	b.Skip([]string{"2"})
	select {
	case <-cut:
	case <-time.After(10 * time.Second):
		t.Fatal("the listing goes on")
	}
	b.Unskip([]string{"2"})
	testutil.Eventually(t, 10*time.Second, "the size", func() bool { return b.Counts().WaitingBytes == 10 })
}
