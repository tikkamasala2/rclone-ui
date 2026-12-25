package operations

// A source that isn't there says nothing of what happened to it: a drive that was unplugged, a
// share that didn't mount and a server that is down look like a folder that was moved away. So a
// missing source is never taken for work that is done, with one exception, which has to be proven
// (see moved): a single file that was being moved, whose folder is still there, and which is at
// the destination as it was.

import (
	"context"
	"errors"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/rclone/rclone/fs"
	"github.com/rclone/rclone/fs/cache"
	"github.com/rclone/rclone/fs/fspath"
	"github.com/rclone/rclone/fs/hash"

	"github.com/rclone/rclone-ui/core/errs"
	"github.com/rclone/rclone-ui/core/i18n"
)

// Seen is what a file was like just before it was moved.
type Seen struct {
	Size int64     `json:"size"`
	Mod  time.Time `json:"mod"`
	// Hash and Type are set for a source that has its hashes at hand.
	Hash string    `json:"hash,omitempty"`
	Type hash.Type `json:"type,omitempty"`
	// Done is set once the move has succeeded. A folder that is moved has nothing else noted.
	Done bool `json:"done,omitempty"`
}

// Journal keeps what was seen of the files that are being moved, over a restart.
type Journal interface {
	// Seen returns what was noted of an item before the app was closed.
	Seen(id string) (Seen, bool)
	// Moving notes an item just before it is moved, and returns once that is kept.
	Moving(id string, seen Seen)
	// Moved notes that an item has been moved, and returns once that is kept.
	Moved(id string)
}

// SetJournal is for a new board, before Plan.Run.
func (b *Board) SetJournal(j Journal) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.journal = j
}

// fromBefore reports whether the board was restored from what was kept over a restart.
func (b *Board) fromBefore() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.wasRestored
}

func (b *Board) getJournal() Journal {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.journal
}

// errNoSource is why a step fails whose source can't be found.
func errNoSource() error {
	return errs.Sentence(i18n.M("The source can't be found. If it is on a drive or server that isn't connected, connect it and retry."))
}

// errNoDestination is why a step fails whose destination is on a drive that isn't there.
func errNoDestination() error {
	return errs.Sentence(i18n.M("The destination can't be found. If it is on a drive or server that isn't connected, connect it and retry."))
}

// errMayHaveMoved is why a move fails that had been started before, and finds its source gone
// from a folder that is still there, with something at the destination.
func errMayHaveMoved() error {
	return errs.Sentence(i18n.M("The source is no longer there. It may have been moved before Rclone UI closed: check the destination. If it is on a drive or server that isn't connected, connect it and retry."))
}

// transfers reports whether a step copies or moves something from a source.
func (s Step) transfers() bool {
	switch s.Op {
	case OpCopy, OpMove, OpCopyFile, OpMoveFile:
		return !s.Rename && s.Src != ""
	}
	return false
}

// between reports whether a step puts something from a source into a destination. A sync from a
// folder that is left of an unmounted drive would delete everything at its destination.
func (s Step) between() bool { return s.transfers() || s.Op == OpSync || s.Op == OpBisync }

// pathHere returns the path of a source that is written as a path of this computer.
func pathHere(src string) (string, bool) {
	parsed, err := fspath.Parse(src)
	if err != nil || parsed.Name != "" && parsed.Name != ":local" {
		return "", false
	}
	return parsed.Path, true
}

// NoteMounts records, for each step, the drives or shares that its source and destination on
// this computer are on. An unmounted one can leave its folder behind, empty: as a source it reads
// as one with nothing left in it, and as a destination it takes files onto the system's disk.
func (p Plan) NoteMounts() Plan {
	steps := append([]Step(nil), p.Steps...)
	for i, s := range steps {
		if dir, ok := pathHere(s.Src); ok && s.between() && s.SrcMount == "" {
			steps[i].SrcMount = mountOf(dir)
		}
		if dir, ok := pathHere(s.Dst); ok && (s.between() || s.Op == OpCopyURL) && s.DstMount == "" {
			steps[i].DstMount = mountOf(dir)
		}
	}
	p.Steps = steps
	return p
}

// sourceAway reports whether the step's source can't be read now.
func sourceAway(ctx context.Context, s Step) bool {
	src, err := cache.Get(ctx, s.Src)
	if err != nil {
		return !errors.Is(err, fs.ErrorIsFile)
	}
	if s.SrcRemote != "" {
		_, err = src.NewObject(ctx, s.SrcRemote)
	} else {
		_, err = src.List(ctx, "")
	}
	return err != nil
}

// emptyPrefix reports whether a source that holds folders only as parts of its files' names holds
// nothing: a folder that isn't there lists as an empty one there, without an error.
func emptyPrefix(ctx context.Context, s Step) bool {
	src, err := cache.Get(ctx, s.Src)
	if err != nil || !src.Features().BucketBased {
		return false
	}
	has, err := holdsAFolder(ctx, src)
	return err == nil && !has
}

// seenOf reads what a file to be moved is like.
func seenOf(ctx context.Context, s Step) (Seen, bool) {
	src, err := cache.Get(ctx, s.Src)
	if err != nil {
		return Seen{}, false
	}
	o, err := src.NewObject(ctx, s.SrcRemote)
	if err != nil {
		return Seen{}, false
	}
	seen := Seen{Size: o.Size(), Mod: o.ModTime(ctx)}
	if ty := src.Hashes().GetOne(); ty != hash.None && !src.Features().SlowHash {
		if sum, err := o.Hash(ctx, ty); err == nil {
			seen.Hash, seen.Type = sum, ty
		}
	}
	return seen, true
}

// moved reports whether the file of a move that was in progress has arrived: its folder is there
// and can be read, the file is not in it, and the destination has it with the size that it had,
// and the time and hash where both sides tell them.
func moved(ctx context.Context, s Step, seen Seen) bool {
	if s.Op != OpMoveFile || s.Rename || seen.Size < 0 || !mounted(s.SrcMount) {
		return false
	}
	src, err := cache.Get(ctx, s.Src)
	if err != nil {
		return false
	}
	dir := path.Dir(strings.TrimPrefix(s.SrcRemote, "/"))
	if dir == "." {
		dir = ""
	}
	if _, err := src.List(ctx, dir); err != nil {
		return false
	}
	if _, err := src.NewObject(ctx, s.SrcRemote); !errors.Is(err, fs.ErrorObjectNotFound) {
		return false
	}
	dst, err := cache.Get(ctx, s.Dst)
	if err != nil {
		return false
	}
	o, err := dst.NewObject(ctx, s.DstRemote)
	if err != nil || o.Size() != seen.Size {
		return false
	}
	if window := fs.GetModifyWindow(ctx, src, dst); window != fs.ModTimeNotSupported {
		if d := o.ModTime(ctx).Sub(seen.Mod); d > window || d < -window {
			return false
		}
	}
	if seen.Hash != "" && dst.Hashes().Contains(seen.Type) {
		if sum, err := o.Hash(ctx, seen.Type); err != nil || sum != seen.Hash {
			return false
		}
	}
	return true
}

// guard runs a step with the checks of its source around it.
func guard(ctx context.Context, s Step, id string, board *Board, run func() error) error {
	away := func() error {
		switch {
		case !mounted(s.SrcMount):
			return errNoSource()
		case !mounted(s.DstMount):
			return errNoDestination()
		}
		return nil
	}
	if err := away(); err != nil {
		return err
	}
	// The journal is of moves only, and started is set for one that an earlier run had begun.
	var journal Journal
	if (s.Op == OpMove || s.Op == OpMoveFile) && !s.Rename {
		journal = board.getJournal()
	}
	started := false
	if journal != nil {
		var seen Seen
		seen, started = journal.Seen(id)
		if started && moved(ctx, s, seen) {
			journal.Moved(id)
			return nil
		}
		if s.Op == OpMove {
			journal.Moving(id, Seen{})
		} else if seen, ok := seenOf(ctx, s); ok {
			journal.Moving(id, seen)
		}
	}
	if s.transfers() && (s.Again || board.fromBefore()) && s.Folder() && emptyPrefix(ctx, s) {
		return errNoSource()
	}
	err := run()
	// A drive that went away while the step ran can have ended it well all the same.
	if ctx.Err() == nil {
		if gone := away(); gone != nil {
			return gone
		}
	}
	switch {
	case err == nil:
		if journal != nil {
			journal.Moved(id)
		}
	case ctx.Err() == nil && s.transfers() && sourceAway(ctx, s):
		fs.Logf(nil, "%s: %v", s.Source(), err)
		if started && leftEmpty(ctx, s) {
			return errMayHaveMoved()
		}
		return errNoSource()
	}
	return err
}

// leftEmpty reports whether the folder that a moved folder was in is there without it, and the
// destination holds something, which is how a move that has happened looks. A single file has its
// own proof (see moved).
func leftEmpty(ctx context.Context, s Step) bool {
	if s.Op != OpMove {
		return false
	}
	parent, name, err := fspath.Split(strings.TrimRight(s.Src, "/"))
	if err != nil || parent == "" || name == "" {
		return false
	}
	src, err := cache.Get(ctx, parent)
	if err != nil {
		return false
	}
	entries, err := src.List(ctx, "")
	if err != nil || slices.ContainsFunc(entries, func(e fs.DirEntry) bool { return path.Base(e.Remote()) == name }) {
		return false
	}
	dst, err := cache.Get(ctx, s.Dst)
	if err != nil {
		return false
	}
	entries, err = dst.List(ctx, "")
	return err == nil && len(entries) > 0
}
