package operations

import (
	"context"
	"sync"

	"github.com/rclone/rclone-ui/core/rclone"
)

// workers copy the files of split folders, each on a goroutine that an rclone job manages, so
// that a fatal error of rclone's is recovered. A worker takes one file after another, because
// rclone keeps each job and its contexts for a while after it ends, which for a job per file is
// gigabytes for a large folder.
type workers struct {
	ctx   context.Context
	group string
	next  chan queued
	stop  chan struct{}
	wg    sync.WaitGroup
}

type queued struct {
	work *fileWork
	id   string
}

func newWorkers(ctx context.Context, group string) *workers {
	// A worker outlives a stop, to settle the files that it was given.
	return &workers{ctx: context.WithoutCancel(ctx), group: group, next: make(chan queued), stop: make(chan struct{})}
}

// do hands a file to a free worker, or to a new one.
func (w *workers) do(work *fileWork, id string) {
	q := queued{work, id}
	select {
	case w.next <- q:
		return
	default:
	}
	w.wg.Go(func() {
		_, _ = rclone.Run(w.ctx, rclone.CallOpts{Group: w.group}, func(context.Context) error {
			for {
				q.work.run(q.id)
				select {
				case q = <-w.next:
				case <-w.stop:
					return nil
				}
			}
		})
	})
}

// close ends the workers, once every file that was handed over has settled.
func (w *workers) close() {
	close(w.stop)
	w.wg.Wait()
}
