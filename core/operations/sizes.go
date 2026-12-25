package operations

import (
	"context"
	"path"

	"github.com/rclone/rclone/fs"
	"github.com/rclone/rclone/fs/cache"

	"github.com/rclone/rclone-ui/core/rclone"
)

// maxSizeListings is how many folders are listed for the sizes of a transfer's dropped files.
const maxSizeListings = 20

type parent struct{ fs, dir string }

// unsized returns the dropped files that wait or are held without a size, by the folder that they
// are in, in the order that they run.
func (b *Board) unsized(p Plan) (order []parent, files map[parent]map[string]int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	files = map[parent]map[string]int{}
	for _, it := range b.pending {
		if it.of != nil || it.claimed() || it.Size >= 0 {
			continue
		}
		s := p.Steps[it.Step]
		// A rename moves no data.
		if s.Op != OpCopyFile && s.Op != OpMoveFile || s.Rename {
			continue
		}
		dir := path.Dir(s.SrcRemote)
		if dir == "." {
			dir = ""
		}
		in := parent{s.Src, dir}
		if files[in] == nil {
			files[in] = map[string]int{}
			order = append(order, in)
		}
		files[in][s.SrcRemote] = it.Step
	}
	return order, files
}

// NeedsSizes reports whether ReadSizes would list anything.
func (b *Board) NeedsSizes(p Plan) bool {
	order, _ := b.unsized(p)
	return len(order) > 0
}

func (b *Board) setSizes(sizes map[int]int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for step, size := range sizes {
		if step < len(b.steps) && size >= 0 {
			b.steps[step].Size = size
		}
	}
}

// ReadSizes finds the sizes of the dropped files that haven't started, by listing each folder
// that they are in once, at most maxSizeListings of them. It calls found after each listing that
// gave a size. A folder that can't be read leaves its sizes unknown, and nothing else changes.
func ReadSizes(ctx context.Context, p Plan, b *Board, found func()) {
	order, _ := b.unsized(p)
	for _, in := range order[:min(len(order), maxSizeListings)] {
		// What started meanwhile needs no listing.
		_, files := b.unsized(p)
		want := files[in]
		if len(want) == 0 || ctx.Err() != nil {
			continue
		}
		sizes := map[int]int64{}
		_, err := rclone.Run(ctx, rclone.CallOpts{}, func(ctx context.Context) error {
			f, err := cache.Get(ctx, in.fs)
			if err != nil {
				return err
			}
			entries, err := f.List(ctx, in.dir)
			if err != nil {
				return err
			}
			for _, e := range entries {
				if o, ok := e.(fs.Object); ok {
					if step, ok := want[o.Remote()]; ok {
						sizes[step] = o.Size()
					}
				}
			}
			return nil
		})
		if err != nil {
			fs.Debugf(nil, "Couldn't read the sizes in %q: %v", path.Join(in.fs, in.dir), err)
			continue
		}
		if len(sizes) > 0 {
			b.setSizes(sizes)
			found()
		}
	}
}
