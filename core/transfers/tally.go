package transfers

import (
	"cmp"
	"slices"

	"github.com/rclone/rclone/fs/accounting"
	"github.com/rclone/rclone/fs/rc"

	"github.com/rclone/rclone-ui/core/operations"
	"github.com/rclone/rclone-ui/core/rclone"
)

// counters is what the numbers of a transfer are read from: the stats of one group of rclone's, or
// a tally.
type counters interface {
	rclone.Reporter
	GetBytes() int64
	GetTransfers() int64
	GetErrors() int64
	GetChecks() int64
	GetDeletes() int64
	DeletedDirs(add int64) int64
	Renames(add int64) int64
	Transferred() []accounting.TransferSnapshot
	SetMaxCompletedTransfers(n int) *accounting.StatsInfo
	RemoveDoneTransfers()
}

// tally adds up what a transfer's own group and those of its folders have counted (see
// operations.StepStats). Without any of those it is the transfer's group.
type tally struct {
	own *accounting.StatsInfo
	rec *operations.Record
}

func (t tally) all() []*accounting.StatsInfo {
	all := []*accounting.StatsInfo{t.own}
	for _, s := range t.rec.StepStats() {
		all = append(all, s.StatsInfo)
	}
	return all
}

func (t tally) sum(of func(*accounting.StatsInfo) int64) (n int64) {
	for _, s := range t.all() {
		n += of(s)
	}
	return n
}

func (t tally) GetBytes() int64     { return t.sum((*accounting.StatsInfo).GetBytes) }
func (t tally) GetTransfers() int64 { return t.sum((*accounting.StatsInfo).GetTransfers) }
func (t tally) GetErrors() int64    { return t.sum((*accounting.StatsInfo).GetErrors) }
func (t tally) GetChecks() int64    { return t.sum((*accounting.StatsInfo).GetChecks) }
func (t tally) GetDeletes() int64   { return t.sum((*accounting.StatsInfo).GetDeletes) }

// DeletedDirs and Renames add to the transfer's own group, as rclone's do, and return the sum.
func (t tally) DeletedDirs(add int64) int64 {
	t.own.DeletedDirs(add)
	return t.sum(func(s *accounting.StatsInfo) int64 { return s.DeletedDirs(0) })
}

func (t tally) Renames(add int64) int64 {
	t.own.Renames(add)
	return t.sum(func(s *accounting.StatsInfo) int64 { return s.Renames(0) })
}

// Transferred returns the finished files in the order that rclone started them, as one group
// lists them.
func (t tally) Transferred() []accounting.TransferSnapshot { return t.transferred(t.rec.StepStats()) }

// take is Transferred for the tick, which records the files that it gets. Only what it has read
// may be cut down.
func (t tally) take() []accounting.TransferSnapshot {
	// Read before the files, so that a folder that ends meanwhile isn't taken as read.
	steps := t.rec.StepStats()
	out := t.transferred(steps)
	for _, s := range steps {
		if s.Ended && !s.Read {
			t.rec.MarkRead(s.Step)
		}
	}
	return out
}

// finished is what the tick records of rn's finished files.
func (rn *running) finished() []accounting.TransferSnapshot {
	if t, ok := rn.stats.(tally); ok {
		return t.take()
	}
	return rn.stats.Transferred()
}

func (t tally) transferred(steps []operations.StepStats) []accounting.TransferSnapshot {
	out := t.own.Transferred()
	for _, s := range steps {
		out = append(out, s.Transferred()...)
	}
	if len(steps) > 0 {
		slices.SortStableFunc(out, func(a, b accounting.TransferSnapshot) int { return a.StartedAt.Compare(b.StartedAt) })
	}
	return out
}

// RemoteStats adds up the numbers of rclone.Stats.
func (t tally) RemoteStats(short bool) (rc.Params, error) {
	steps := t.rec.StepStats()
	if len(steps) == 0 {
		return t.own.RemoteStats(short)
	}
	all := []rclone.Stats{activeOnly(rclone.StatsOf(t.own, short))}
	for _, s := range steps {
		st := activeOnly(rclone.StatsOf(s, short))
		// The same path can be in progress in two folders.
		for i := range st.Transferring {
			st.Transferring[i].Name = s.Prefix + st.Transferring[i].Name
		}
		for i := range st.Checking {
			st.Checking[i] = s.Prefix + st.Checking[i]
		}
		all = append(all, st)
	}
	return rclone.AddStats(all).Params(), nil
}

// activeOnly leaves out the speed of a group with nothing in transfer: rclone stops averaging then,
// and keeps the last figure, also of a folder that ended long ago.
func activeOnly(st rclone.Stats) rclone.Stats {
	if len(st.Transferring) == 0 {
		st.Speed = 0
	}
	return st
}

// SetMaxCompletedTransfers sets how many finished files are kept: n by each group that may still
// get one, or that hasn't been read since, and n by all the other ended folders together.
func (t tally) SetMaxCompletedTransfers(n int) *accounting.StatsInfo {
	t.own.SetMaxCompletedTransfers(n)
	steps := t.rec.StepStats()
	ended := 0
	for _, s := range steps {
		if s.Read {
			ended++
		}
	}
	for _, s := range steps {
		if s.Read {
			s.SetMaxCompletedTransfers(n / ended)
		}
	}
	return t.own
}

func (t tally) RemoveDoneTransfers() {
	for _, s := range t.all() {
		s.RemoveDoneTransfers()
	}
}

// keyOf tells a finished file from the others. rclone gives no source for a file that it deletes,
// but the group says which folder it was in.
func keyOf(snap accounting.TransferSnapshot) fileKey {
	return fileKey{cmp.Or(snap.SrcFs, snap.Group), snap.Name, snap.What}
}
