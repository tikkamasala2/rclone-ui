package operations

import (
	"context"
	"slices"

	"github.com/rclone/rclone/fs"
)

// maxNoted is how many waiting files of a sync are kept.
const maxNoted = 5000

// NotedFile is a file that a sync has found it has to copy, by its path below the source.
type NotedFile struct {
	Name string
	Size int64
}

// noted holds the files that a sync's comparison says are still to be copied. It is filled by
// rclone's logger, so it costs no listing of its own.
type noted struct {
	sizes map[string]int64
	// order has the names as they were found, and some that have left sizes.
	order []string
	// over is set once a file was found that there was no room for.
	over bool
	// countOnly is set when the comparison doesn't say what rclone will copy, and off when
	// nothing is copied.
	countOnly, off bool
	version        int
}

// setNoting says how the files of a whole plan can be told, before it runs.
func (r *Record) setNoting(ctx context.Context, bisync bool) {
	ci := fs.GetConfig(ctx)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.noted.off = ci.DryRun
	// A renamed file is found by the same comparison as a new one, and --compare-dest and
	// --copy-dest copy less than it finds.
	r.noted.countOnly = bisync || ci.TrackRenames || len(ci.CompareDest) > 0 || len(ci.CopyDest) > 0
}

func (r *Record) note(name string, size int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := &r.noted
	if n.off || n.countOnly {
		return
	}
	if _, ok := n.sizes[name]; !ok {
		if len(n.sizes) >= maxNoted {
			n.over = true
			return
		}
		if n.sizes == nil {
			n.sizes = map[string]int64{}
		}
		n.order = append(n.order, name)
	}
	n.sizes[name] = size
	n.version++
}

// Finished takes the files that have been copied, or have failed, out of the noted ones.
func (r *Record) Finished(names ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := &r.noted
	for _, name := range names {
		if _, ok := n.sizes[name]; ok {
			delete(n.sizes, name)
			n.version++
		}
	}
	if len(n.order) > 2*len(n.sizes)+16 {
		seen := make(map[string]bool, len(n.sizes))
		n.order = slices.DeleteFunc(n.order, func(name string) bool {
			_, ok := n.sizes[name]
			drop := !ok || seen[name]
			seen[name] = true
			return drop
		})
	}
}

// Waiting is what a whole plan is known to have still to copy, without the names in active.
type Waiting struct {
	Files []NotedFile
	// CountOnly is set when the names aren't known, and Over when there are more than Files.
	CountOnly, Over, Off bool
	// Version changes with the noted files.
	Version int
}

func (r *Record) Waiting(active map[string]bool) Waiting {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := &r.noted
	out := Waiting{CountOnly: n.countOnly, Over: n.over, Off: n.off, Version: n.version}
	seen := make(map[string]bool, len(n.sizes))
	for _, name := range n.order {
		if size, ok := n.sizes[name]; ok && !active[name] && !seen[name] {
			seen[name] = true
			out.Files = append(out.Files, NotedFile{name, size})
		}
	}
	return out
}

// JoinPath is the path of remote in the folder f.
func JoinPath(f, remote string) string { return joinFs(f, remote) }
