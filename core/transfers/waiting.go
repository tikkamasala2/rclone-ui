package transfers

// What rclone orders itself, and what the list needs to know of dropped files before they start.

import (
	"context"
	"path"
	"strings"

	"github.com/rclone/rclone-ui/core/bus"
	"github.com/rclone/rclone-ui/core/operations"
	"github.com/rclone/rclone-ui/core/rclone"
)

// readSizes lists the folders of p's dropped files in the background, for their sizes, the first
// time that some of them wait. The caller holds mu.
func (s *Service) readSizes(p *pending) {
	if p == nil || p.sized || p.free || !p.board.NeedsSizes(p.rw.plan) {
		return
	}
	p.sized = true
	s.run.Go("transfers.sizes", func(stop context.Context) {
		ctx, cancel := context.WithCancel(p.ctx)
		defer cancel()
		defer context.AfterFunc(stop, cancel)()
		operations.ReadSizes(ctx, p.rw.plan, p.board, func() {
			s.bus.Publish(bus.TransfersPending, bus.TransfersPendingData{IDs: []string{p.rw.id}})
		})
	})
}

// waiting returns the files that a running sync or bisync still has to copy, by the names that
// are known, and how many there are.
func (rn *running) waiting() ([]operations.NotedFile, int) {
	if !rn.plan.Whole() || rn.dryRun {
		return nil, 0
	}
	var finished []string
	for _, snap := range rn.stats.Transferred() {
		if !snap.Checked {
			finished = append(finished, snap.Name)
		}
	}
	rn.rec.Finished(finished...)
	stats := rclone.StatsOf(rn.stats, false)
	active := make(map[string]bool, len(stats.Transferring))
	for _, t := range stats.Transferring {
		active[t.Name] = true
	}
	w := rn.rec.Waiting(active)
	// rclone's own count of the files that it has queued.
	queued := int(max(stats.TotalTransfers-rn.stats.GetTransfers()-int64(len(stats.Transferring)), 0))
	switch {
	case w.Off:
		return nil, 0
	case w.CountOnly:
		return nil, queued
	case w.Over:
		return w.Files, max(queued, len(w.Files))
	}
	return w.Files, len(w.Files)
}

// waitingMark is what tells that a sync's list of waiting files has changed.
type waitingMark struct{ count, version int }

func (rn *running) waitingMark() waitingMark {
	if !rn.plan.Whole() {
		return waitingMark{}
	}
	_, count := rn.waiting()
	return waitingMark{count, rn.rec.Waiting(nil).Version}
}

func matching(files []operations.NotedFile, search string) []operations.NotedFile {
	if search == "" {
		return files
	}
	needle := strings.ToLower(search)
	var out []operations.NotedFile
	for _, f := range files {
		if strings.Contains(strings.ToLower(f.Name), needle) {
			out = append(out, f)
		}
	}
	return out
}

// waitingItem is the read-only row of a file that a sync still has to copy.
func waitingItem(p *pending, action Action, f operations.NotedFile) PendingItem {
	step := p.rw.plan.Steps[0]
	return PendingItem{
		ItemRef: ItemRef{Transfer: p.rw.id, Item: "0/" + f.Name}, Seq: p.seq, Action: action,
		Name: path.Base(f.Name), Source: operations.JoinPath(step.Src, f.Name),
		Destination: operations.JoinPath(step.Dst, f.Name), Size: f.Size, State: operations.ItemWaiting,
	}
}
