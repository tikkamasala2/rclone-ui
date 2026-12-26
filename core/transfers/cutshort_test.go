package transfers

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/rclone/rclone/fs"
	"github.com/rclone/rclone/fs/cache"

	"github.com/rclone/rclone-ui/core/internal/testutil"
	"github.com/rclone/rclone-ui/core/operations"
)

// stuck is a remote whose listings hang until they are stopped, or let go.
type stuck struct {
	*counted
	gone chan struct{}
}

func (s *stuck) List(ctx context.Context, dir string) (fs.DirEntries, error) {
	s.lists.Add(1)
	select {
	case <-s.gone:
	case <-ctx.Done():
	}
	return s.counted.Fs.List(context.WithoutCancel(ctx), dir)
}

// stuckFolders is a plan for two folders of two files each, whose listings hang.
func stuckFolders(t *testing.T, op string) (p *operations.Plan, dst string, listing func() bool, letGo func()) {
	t.Helper()
	p, dst = planOf(), t.TempDir()
	gone := make(chan struct{})
	var all []*counted
	n := 2
	if op == operations.OpSync {
		n = 1
	}
	for _, name := range []string{"one", "two"}[:n] {
		src := t.TempDir()
		writeFile(t, filepath.Join(src, "a"), 10)
		writeFile(t, filepath.Join(src, "b"), 10)
		c, remote := newCounted(t, src)
		cache.Put(remote, &stuck{c, gone})
		all = append(all, c)
		p.Steps = append(p.Steps, operations.Step{Op: op, Src: remote, Dst: filepath.ToSlash(filepath.Join(dst, name))})
	}
	return p, dst, func() bool {
		return !slices.ContainsFunc(all, func(c *counted) bool { return c.lists.Load() == 0 })
	}, func() { close(gone) }
}

func operationOf(op string) func(*Spec) {
	return func(s *Spec) {
		s.Form.Operation = map[string]operations.Operation{operations.OpCopy: operations.OperationCopy,
			operations.OpMove: operations.OperationMove, operations.OpSync: operations.OperationSync}[op]
	}
}

func arrived(t *testing.T, dst string, folders int) {
	t.Helper()
	for _, name := range []string{"one", "two"}[:folders] {
		if got := present(filepath.Join(dst, name), "a", "b"); len(got) != 2 {
			t.Errorf("%s has %v", name, got)
		}
	}
}

// Retry offers the folders that were stopped while they were listed.
func TestRetryOffersFoldersStoppedWhileListed(t *testing.T) {
	for _, op := range []string{operations.OpCopy, operations.OpMove} {
		t.Run(op, func(t *testing.T) {
			f := newFixture(t)
			f.s.SetQueueFiles(false)
			p, dst, listing, letGo := stuckFolders(t, op)
			st := f.plan(p, operationOf(op))
			testutil.Eventually(t, 10*time.Second, "the listings", listing)
			f.stop(st.ID)
			if got := f.wait(st.ID); got.State != StateStopped || got.Error != "" {
				t.Fatalf("%s %q", got.State, got.Error)
			}
			letGo()
			again, err := f.s.Retry(f.ctx, st.ID, nil)
			if err != nil {
				t.Fatal(err)
			}
			if got := f.wait(again.ID); got.State != StateCompleted {
				t.Errorf("the retry: %s %s", got.State, got.Error)
			}
			arrived(t, dst, 2)
		})
	}
}

// After an update, what was stopped while it was listed goes on. After a quit it comes back paused.
func TestFoldersStoppedWhileListedComeBack(t *testing.T) {
	for _, op := range []string{operations.OpCopy, operations.OpMove, operations.OpSync} {
		for name, resume := range map[string]bool{"update": true, "quit": false} {
			t.Run(op+" "+name, func(t *testing.T) {
				f := newFixture(t)
				f.s.SetQueueFiles(false)
				p, dst, listing, letGo := stuckFolders(t, op)
				st := f.plan(p, operationOf(op))
				testutil.Eventually(t, 10*time.Second, "the listings", listing)
				f.s.Shutdown(f.ctx, resume)
				letGo()
				f.restart(func(s *Service) { s.SetQueueFiles(false) })
				var next string
				if err := f.db.R.QueryRow(`SELECT id FROM transfers WHERE retry_of = ?`, st.ID).Scan(&next); err != nil {
					t.Fatal("nothing goes on from it:", err)
				}
				if !resume {
					if got := f.states(next); len(got) != len(p.Steps) {
						t.Errorf("waiting: %v", got)
					}
					f.changed(Changed{Changed: 1})(f.s.Hold([]ItemRef{{next, ""}}, false))
				}
				if got := f.wait(next); got.State != StateCompleted {
					t.Errorf("%s %s", got.State, got.Error)
				}
				arrived(t, dst, len(p.Steps))
			})
		}
	}
}

// A transfer that is stopped before its first step did nothing. Retry offers all of it but what was
// removed from the queue.
func TestRetryAfterAStopBeforeTheFirstStep(t *testing.T) {
	for name, want := range map[string][]string{"at once": {"a", "b", "c"}, "after a wait": {"a", "c"}} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			p, dst := filePlan(t, "a", "b", "c")
			var st Started
			if name == "at once" {
				f.s.inserted = func(id string) { f.s.inserted = nil; f.stop(id) }
				st = f.plan(p)
			} else {
				f.pause(true)
				st = f.plan(p, func(s *Spec) {
					s.Ready = func(ctx context.Context) error {
						f.stop(st.ID)
						<-ctx.Done()
						return ctx.Err()
					}
				})
				f.changed(Changed{Changed: 1})(f.s.Skip(f.ctx, []ItemRef{{st.ID, "1"}}))
				f.pause(false)
			}
			if got := f.wait(st.ID); got.State != StateStopped || got.Error != "" {
				t.Fatalf("%s %q", got.State, got.Error)
			}
			again, err := f.s.Retry(f.ctx, st.ID, nil)
			if err != nil {
				t.Fatal(err)
			}
			f.wait(again.ID)
			if got := present(dst, "a", "b", "c"); !slices.Equal(got, want) {
				t.Errorf("copied %v, want %v", got, want)
			}
		})
	}
}
