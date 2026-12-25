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
}

// Journal keeps what was seen of the files that are being moved, over a restart.
type Journal interface {
	// Seen returns what was noted of an item before the app was closed.
	Seen(id string) (Seen, bool)
	// Moving notes an item just before it is moved, and returns once that is kept.
	Moving(id string, seen Seen)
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

// transfers reports whether a step copies or moves something from a source.
func (s Step) transfers() bool {
	switch s.Op {
	case OpCopy, OpMove, OpCopyFile, OpMoveFile:
		return !s.Rename && s.Src != ""
	}
	return false
}

// pathHere returns the path of a source that is written as a path of this computer.
func pathHere(src string) (string, bool) {
	parsed, err := fspath.Parse(src)
	if err != nil || parsed.Name != "" && parsed.Name != ":local" {
		return "", false
	}
	return parsed.Path, true
}

// NoteMounts records, for each copy and move from this computer, the drive or share that its
// source is on. An unmounted one can leave its folder behind, empty, which reads as a source with
// nothing left in it.
func (p Plan) NoteMounts() Plan {
	steps := append([]Step(nil), p.Steps...)
	for i, s := range steps {
		if !s.transfers() || s.SrcMount != "" {
			continue
		}
		if dir, ok := pathHere(s.Src); ok {
			steps[i].SrcMount = mountOf(dir)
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
	if !s.transfers() {
		return run()
	}
	if !mounted(s.SrcMount) {
		return errNoSource()
	}
	if j := board.getJournal(); j != nil && s.Op == OpMoveFile {
		if seen, ok := j.Seen(id); ok && moved(ctx, s, seen) {
			return nil
		}
		if seen, ok := seenOf(ctx, s); ok {
			j.Moving(id, seen)
		}
	}
	if (s.Again || board.fromBefore()) && s.Folder() && emptyPrefix(ctx, s) {
		return errNoSource()
	}
	err := run()
	if err == nil && !mounted(s.SrcMount) {
		return errNoSource()
	}
	if err != nil && ctx.Err() == nil && sourceAway(ctx, s) {
		fs.Logf(nil, "%s: %v", s.Source(), err)
		return errNoSource()
	}
	return err
}
