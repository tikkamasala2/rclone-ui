package operations

// rclone knows the files in progress of a stats group by their path in the folder that they are
// copied from, and keeps one count of what is queued. Two folders in one group mix both up: of two
// files with the same path only one is listed, counted and measured, and the last folder that
// queues something says how much is left of all. So each folder of a plan of several steps counts
// in a group of its own, and what reads a transfer's numbers adds them up.

import (
	"context"
	"strconv"
	"strings"

	"github.com/rclone/rclone/fs"
	"github.com/rclone/rclone/fs/accounting"

	"github.com/rclone/rclone-ui/core/rclone"
)

// StepStats is what one folder step has counted.
type StepStats struct {
	*accounting.StatsInfo
	Step int
	// Prefix goes before the path of a file in progress, which tells it from a file of another
	// folder.
	Prefix string
	// Ended is set once the step has ended.
	Ended bool
	// Read is set once the finished files have been read after the step ended (see MarkRead).
	Read bool
}

// stepGroups holds the groups of a record's folder steps, in the order that they started.
type stepGroups struct {
	// completed is how many finished files a group keeps, and 0 while the steps share the
	// plan's group.
	completed int
	steps     []stepGroup
	// found has the steps whose folder rclone has gone through (see hear).
	found map[int]bool
	// named counts the folder steps whose source a name stands for (see namesOf).
	named map[string]int
}

type stepGroup struct {
	step          int
	group, prefix string
	stats         *accounting.StatsInfo
	read          bool
}

// CountApart gives the folder steps of a plan of several steps a stats group each, which keeps the
// last completed finished files. It is for a new record, before Plan.Run. Who reads the plan's
// group has to add StepStats to it, and to call DropStats at the end.
func (r *Record) CountApart(completed int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.groups.completed = completed
}

// StepStats returns the stats of the folder steps that have a group of their own, in the order
// that they started.
func (r *Record) StepStats() []StepStats {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]StepStats, 0, len(r.groups.steps))
	for _, g := range r.groups.steps {
		out = append(out, StepStats{
			StatsInfo: g.stats, Step: g.step, Prefix: g.prefix, Ended: r.steps[g.step].Ended, Read: g.read,
		})
	}
	return out
}

// MarkRead notes that the finished files of step i, which had ended, have been recorded. Its group
// gets no more of them, so the ones kept may be cut down.
func (r *Record) MarkRead(i int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for k := range r.groups.steps {
		if r.groups.steps[k].step == i {
			r.groups.steps[k].read = true
		}
	}
}

// DropStats lets go of the steps' groups. Their numbers are 0 afterwards.
func (r *Record) DropStats(ctx context.Context) {
	r.mu.Lock()
	steps := r.groups.steps
	r.mu.Unlock()
	for _, g := range steps {
		rclone.DeleteGroup(ctx, g.group)
	}
}

// countsApart reports whether the folders of a plan that runs with ctx's options count in groups
// of their own, which is also what a total of them takes.
func (r *Record) countsApart(ctx context.Context) bool {
	ci := fs.GetConfig(ctx)
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.groups.completed > 0 && ci.MaxTransfer < 0 && ci.MaxDelete < 0 && ci.MaxDeleteSize < 0
}

// groupOf returns the stats group that step i of p counts in: group, which is the plan's, or one
// of its own. ctx has the options that the step runs with.
//
// rclone checks these limits against the numbers of one group. They are for the whole transfer, so
// with any of them set all steps count in the plan's group.
func (r *Record) groupOf(ctx context.Context, p Plan, i int, group string) string {
	s := p.Steps[i]
	if len(p.Steps) < 2 || s.Op != OpCopy && s.Op != OpMove || !r.countsApart(ctx) {
		return group
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, g := range r.groups.steps {
		// A folder that was held back runs a second time.
		if g.step == i {
			return g.group
		}
	}
	if r.groups.named == nil {
		r.groups.named = namesOf(p)
	}
	name := group + "/step/" + strconv.Itoa(i)
	// The group is made here, by the one goroutine that starts the steps, because rclone makes
	// two when two goroutines ask for a new one at once.
	stats := accounting.StatsGroup(ctx, name)
	stats.SetMaxCompletedTransfers(r.groups.completed)
	r.groups.steps = append(r.groups.steps, stepGroup{step: i, group: name, prefix: prefixOf(p, i, r.groups.named), stats: stats})
	return name
}

// namesOf counts, for each name that could stand for a source of p's folders, how many of them it
// could stand for: the source, the folder's own name, and each of its ends.
func namesOf(p Plan) map[string]int {
	named := map[string]int{}
	for _, s := range p.Steps {
		if s.Op != OpCopy && s.Op != OpMove {
			continue
		}
		src := strings.TrimRight(s.Src, "/")
		names := map[string]bool{src: true, lastName(s.Src): true}
		for i := range src {
			if src[i] == '/' || src[i] == ':' {
				names[src[i+1:]] = true
			}
		}
		for name := range names {
			named[name]++
		}
	}
	return named
}

// prefixOf names the folder of step i before the paths of its files: by the folder's own name,
// or by as much of the source as it takes to tell it from the plan's other folders, which named
// counts. Source paths end with what it gives, which is how a page finds a file in progress.
func prefixOf(p Plan, i int, named map[string]int) string {
	name := lastName(p.Steps[i].Src)
	parts := strings.Split(strings.TrimRight(p.Steps[i].Src, "/"), "/")
	for n := 2; named[name] > 1; n++ {
		if n >= len(parts) {
			// The whole source.
			name = p.Steps[i].Src
			break
		}
		name = strings.Join(parts[len(parts)-n:], "/")
	}
	// A root, "remote:" or "/", is followed by the path without a slash.
	if strings.HasSuffix(name, ":") || strings.HasSuffix(name, "/") {
		return name
	}
	return name + "/"
}
