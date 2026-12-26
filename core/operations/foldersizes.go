package operations

// A folder that waits for its turn has no size until rclone lists it, and without it a transfer has
// no total. So the folders that wait, and will run as one, are listed ahead, one at a time, only
// for the sum of their files. A folder that starts right away costs nothing: rclone's own listing
// says what is in it (see hear). Nor is the listing of a folder worth going on with once its turn
// has come: rclone then lists it itself, while a move takes files away.

import (
	"context"

	"github.com/rclone/rclone/fs"
	"github.com/rclone/rclone/fs/cache"
	"github.com/rclone/rclone/fs/filter"
	rcops "github.com/rclone/rclone/fs/operations"
	"github.com/rclone/rclone/fs/walk"

	"github.com/rclone/rclone-ui/core/rclone"
)

// sizeCheckers is how many folders of a tree are listed at a time for its size, so that the
// transfer keeps most of what the remote allows.
const sizeCheckers = 4

// sizeFolders finds the sizes of p's folders that wait, in the background. ctx is what the
// folders run in, and group the plan's stats group. The returned stop ends it, and doesn't wait: some
// remotes only answer to a stop once a listing is through, and the transfer's end is not to hang on it.
func (p Plan) sizeFolders(ctx context.Context, group string, b *Board) (stop func()) {
	if p.Whole() || len(p.Steps) < 2 {
		return func() {}
	}
	ctx, cancel := context.WithCancel(ctx)
	go func() {
		tried := map[int]bool{}
		for {
			i, ok := b.nextUnsized(ctx, tried)
			if !ok {
				return
			}
			one, done := b.whileWaiting(ctx, i)
			size, err := p.folderSize(one, group+"/size", p.Steps[i])
			// A listing that was cut short, because the folder stopped waiting, is made again if
			// the folder comes back to the queue.
			if one.Err() == nil {
				tried[i] = true
			}
			switch {
			case err == nil:
				b.setFolderSize(i, size)
			case one.Err() == nil:
				fs.Debugf(nil, "Couldn't read the size of %q: %v", p.Steps[i].Src, err)
			}
			done()
		}
	}()
	return cancel
}

// folderSize adds up the files that s would copy or move from its source, without looking at what
// the destination has. It is -1 for a move that is likely done as a rename, which needs no total.
func (p Plan) folderSize(ctx context.Context, group string, s Step) (int64, error) {
	size := int64(-1)
	defer rclone.DeleteGroup(context.WithoutCancel(ctx), group)
	_, err := rclone.Run(ctx, rclone.CallOpts{Group: group}, func(ctx context.Context) error {
		src, err := cache.Get(ctx, s.Src)
		if err != nil {
			return err
		}
		dst, err := cache.Get(ctx, s.Dst)
		if err != nil {
			return err
		}
		if ctx, err = leaveOutSystemFolders(ctx, src, dst); err != nil {
			return err
		}
		// Only now, so that the remotes, which rclone keeps for the transfer to use, are made
		// with its own options.
		ctx, ci := fs.AddConfig(ctx)
		ci.Checkers = min(ci.Checkers, sizeCheckers)
		if s.Op == OpMove && dst.Features().DirMove != nil && rcops.SameConfig(src, dst) && filter.GetConfig(ctx).InActive() {
			return nil
		}
		var total int64
		err = walk.ListR(ctx, src, "", false, fs.GetConfig(ctx).MaxDepth, walk.ListObjects, func(entries fs.DirEntries) error {
			for _, e := range leaveOut(entries, s.Except) {
				// rclone leaves files without a size out of its total too.
				total += max(e.Size(), 0)
			}
			return ctx.Err()
		})
		if err == nil {
			size = total
		}
		return err
	})
	return size, err
}

// nextUnsized returns the next folder that waits, will run as one and has no size, without the
// ones in tried. It waits while the transfer is paused or held, so that a pause also keeps
// listings from starting, and while a slot is free, because the folder then starts at once. It
// also waits while there is none, because one can come back to the queue. It returns false when
// ctx has ended.
func (b *Board) nextUnsized(ctx context.Context, tried map[int]bool) (int, bool) {
	for {
		b.mu.Lock()
		at := -1
		for _, it := range b.pending {
			if !it.wholeWaiting(b) || it.Size >= 0 || tried[it.Step] {
				continue
			}
			if it.State == ItemHeld || !b.free() {
				at = it.Step
				break
			}
		}
		hold := at < 0 || b.stopped() || b.whole || b.restored
		wake := b.wake
		b.mu.Unlock()
		if ctx.Err() != nil {
			return 0, false
		}
		if !hold {
			return at, true
		}
		select {
		case <-ctx.Done():
		case <-wake:
		}
	}
}

// wholeWaiting reports whether it is a copied or moved folder that waits or is held, and that
// rclone will do as one.
func (it *boardItem) wholeWaiting(b *Board) bool {
	return it.Folder && it.Destination != "" && it.of == nil && it.folder == nil && !it.claimed() && (!it.candidate || b.noSplit)
}

// whileWaiting returns a context that ends when step i doesn't wait any more.
func (b *Board) whileWaiting(ctx context.Context, i int) (context.Context, func()) {
	ctx, cancel := context.WithCancel(ctx)
	go func() {
		for {
			b.mu.Lock()
			waits := b.steps[i].wholeWaiting(b)
			wake := b.wake
			b.mu.Unlock()
			if !waits {
				cancel()
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-wake:
			}
		}
	}()
	return ctx, cancel
}

// setFolderSize sets the size of a folder that still waits. What was listed while it ran would
// lack what had been moved.
func (b *Board) setFolderSize(i int, size int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if it := b.steps[i]; size >= 0 && it.wholeWaiting(b) {
		it.Size = size
		b.changed()
	}
}
