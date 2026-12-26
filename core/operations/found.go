package operations

import (
	"context"

	"github.com/rclone/rclone-ui/core/logs/rclonelog"
)

// foundAll is what rclone's CopyDir and MoveDir log once they have listed and compared everything,
// so that what is still to be copied is all in their queue (stopTransfers in fs/sync/sync.go). It
// is the only sign of it that rclone gives. If a later version words it otherwise, a transfer of
// whole folders shows no percentage, and TestFoundAll fails.
const foundAll = "Waiting for transfers to finish"

// hear returns the context to run step i in as a whole folder. It notes when rclone has found all
// that the step will copy.
func (r *Record) hear(ctx context.Context, i int) context.Context {
	return rclonelog.Listen(ctx, func(msg string) {
		// rclone says it also when a stop has ended its listing early.
		if msg != foundAll || ctx.Err() != nil {
			return
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.groups.found == nil {
			r.groups.found = map[int]bool{}
		}
		r.groups.found[i] = true
	})
}

// Found reports whether rclone has found all that step i, a folder that runs whole, is to copy, so
// that the total of the step's group is the folder's.
func (r *Record) Found(i int) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.groups.found[i]
}
