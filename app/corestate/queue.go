package corestate

import (
	"context"

	"github.com/rclone/rclone-ui/app/launcher/engine"
	"github.com/rclone/rclone-ui/core/bus"
	"github.com/rclone/rclone-ui/core/operations"
	"github.com/rclone/rclone-ui/core/transfers"
)

// Idle reports whether a transfer is paused with nothing in progress.
func Idle(p *bus.TransferProgress) bool {
	return p != nil && p.Paused && len(p.Transferring) == 0 && len(p.Checking) == 0
}

// IsPaused reports whether an open transfer starts nothing until something is resumed.
func IsPaused(t transfers.Transfer, q engine.Queue) bool {
	if t.State != transfers.StateQueued {
		return Idle(t.Live)
	}
	if q.Stopped[t.ID] {
		return true
	}
	// The pause leaves deletes, renames and cleanups alone.
	switch t.Operation {
	case operations.OperationCopy, operations.OperationMove, operations.OperationSync,
		operations.OperationBisync, operations.OperationDownload, operations.OperationSave:
		return q.Paused
	}
	return false
}

// queueOf sums up what the pages show of the queue. groups are every open transfer's, whatever
// the page of items that they came with.
func queueOf(s transfers.QueueState, groups []transfers.PendingGroup) engine.Queue {
	q := engine.Queue{Paused: s.Paused, Stalled: s.Stalled, Waiting: s.Waiting + s.Held}
	for _, g := range groups {
		if !g.Restored && !g.WholeHeld {
			continue
		}
		if g.Running == 0 {
			if q.Stopped == nil {
				q.Stopped = map[string]bool{}
			}
			q.Stopped[g.Transfer] = true
		}
		if g.Restored {
			// Counted as the pages' banner counts it.
			q.Restored += max(g.Total-g.Done-g.Running, 0)
		}
	}
	return q
}

func (s *Store) refreshQueue(ctx context.Context) {
	s.queueRead.do(func() { s.readQueue(ctx) })
}

func (s *Store) readQueue(ctx context.Context) {
	run, ok := s.current()
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	q, err := s.r.Queue(ctx)
	if err != nil {
		s.log.Debug("could not read the queue", "error", err)
		return
	}
	s.mu.Lock()
	changed := s.snap.Ready && s.run == run && !q.Equal(s.snap.Queue)
	if changed {
		s.snap.Queue = q
	}
	s.mu.Unlock()
	if changed {
		s.notify(Queue)
	}
}
