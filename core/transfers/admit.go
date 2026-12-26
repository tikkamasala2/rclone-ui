package transfers

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/rclone/rclone/fs/accounting"

	"github.com/rclone/rclone-ui/core/i18n"
	"github.com/rclone/rclone-ui/core/notifications"
	"github.com/rclone/rclone-ui/core/operations"
	"github.com/rclone/rclone-ui/core/rclone"
)

// pending is a recorded transfer whose rclone job hasn't started.
type pending struct {
	ctx   context.Context
	rw    row
	seq   int64
	owner Owner
	// quiet leaves a failure without a desktop toast, because Start answers with it.
	quiet bool
	ready func(context.Context) error
	// waited is set once the transfer had to wait for its turn.
	waited bool
	// free runs outside the limit: it never waits, and takes no slot. Nor does the pause stop it.
	free bool
	// board holds the items that the transfer has to do.
	board *operations.Board
	// saved is the board's state as it was last kept, and sized is set once the sizes of its
	// dropped files have been asked for. Both are guarded by Service.mu.
	saved string
	sized bool
	// journaled is set once the board has its journal of the files that are being moved.
	journaled bool
}

// unlimited reports whether p only deletes, renames or cleans up, whoever asked for it. None of
// these waits for a turn: a deletion that waited would also delete what was added to the folder
// meanwhile, and none of them uses the bandwidth that the limit shares out.
func unlimited(p operations.Plan) bool {
	return !slices.ContainsFunc(p.Steps, func(s operations.Step) bool {
		switch s.Op {
		case operations.OpDelete, operations.OpDeleteFile, operations.OpPurge, operations.OpCleanup:
			return false
		}
		return !s.Rename
	})
}

// SetLimit sets how many transfers run at once, and 0 for no limit. The waiting ones that fit
// start at once. A lower limit stops nothing.
func (s *Service) SetLimit(n int) {
	s.promote(func() []*pending { return s.queue.setLimit(n) })
}

// SetQueueFiles sets whether the files of a copied folder wait in the queue one by one, for the
// transfers that are started from now on.
func (s *Service) SetQueueFiles(on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.wholeFolders = !on
}

// launch starts p's rclone job, with p's slot already taken. The caller holds startMu for
// reading, and closes launched once the start has been said.
func (s *Service) launch(p *pending) (*running, error) {
	rw, ctx := p.rw, p.ctx
	group := groupOf(rw.id)
	// Get the group before the job starts, and use only this handle afterwards. Looking the
	// group up by name after it was deleted would create it again.
	stats := accounting.StatsGroup(ctx, group)
	stats.SetMaxCompletedTransfers(maxCompleted)

	plan, rec := rw.plan, operations.NewRecord(rw.plan)
	rec.CountApart(maxCompleted)
	ranOut := new(atomic.Bool)
	var ready func(context.Context) error
	if p.waited {
		ready = p.ready
	}
	if keepable(p) && !p.journaled {
		p.journaled = true
		p.board.SetJournal(s.newJournal(rw.id, nil))
	}
	// The job holds here until begin has read whether the transfer was stopped before this.
	cleared := make(chan struct{})
	job, err := rclone.Run(ctx, rclone.CallOpts{Group: group, Async: true}, func(ctx context.Context) error {
		select {
		case <-cleared:
		case <-ctx.Done():
		}
		err := ctx.Err()
		if err == nil && ready != nil {
			err = ready(ctx)
		}
		if err == nil {
			err = plan.Run(ctx, s.exe, rec, p.board)
		} else if ctx.Err() != nil {
			// Nothing starts any more. This records every step as not done.
			_ = plan.Run(ctx, s.exe, rec, p.board)
		}
		ranOut.Store(ctx.Err() == nil)
		return err
	})
	if err != nil {
		return nil, err
	}
	rn := &running{
		id: rw.id, group: group, seq: p.seq, operation: rw.operation, dryRun: rw.dryRun,
		plan: plan, rec: rec, stats: tally{stats, rec}, job: job, ranOut: ranOut,
		owner: p.owner, watcher: p.owner != nil && rw.origin.Kind == OriginWatcher,
		ended: make(chan struct{}), launched: make(chan struct{}),
		quiet: p.quiet && !p.waited, free: p.free, cleared: cleared,
		prev:  map[fileKey]int64{},
		board: p.board, startedMS: s.now().UnixMilli(),
	}
	s.mu.Lock()
	s.running[rw.id] = rn
	s.startTicker()
	s.mu.Unlock()
	s.ends.Add(1)
	job.OnFinish(func() { s.finish(rn) })
	return rn, nil
}

// begin records that rn's job runs, and stops it when the transfer was stopped meanwhile.
func (s *Service) begin(p *pending, rn *running, startedMS int64) error {
	defer close(rn.cleared)
	ctx, rw := p.ctx, p.rw
	state, err := s.markRunning(ctx, rw.id, startedMS)
	if err != nil {
		s.log.ErrorContext(ctx, "marking a transfer running; stopping it", "error", err)
		rn.job.Stop()
		return err
	}
	if state == StateStopped || state == StateInterrupted {
		s.stopJob(rn)
	}
	s.changed(rw.id, state, rw.operation, rw.sources, rw.destination)
	s.log.InfoContext(ctx, "transfer started", "seq", p.seq, "job", rn.job.ID)
	return nil
}

// promote changes the queue with change, and starts the waiting transfers that it admits. It
// does nothing during a shutdown, which takes the waiting ones itself.
func (s *Service) promote(change func() []*pending) {
	type started struct {
		p  *pending
		rn *running
		ms int64
	}
	var (
		run     []started
		refused []*pending
		causes  []error
	)
	s.startMu.RLock()
	if s.stopping.Load() {
		s.startMu.RUnlock()
		return
	}
	s.mu.Lock()
	admitted := change()
	s.mu.Unlock()
	for _, p := range admitted {
		ms := s.now().UnixMilli()
		rn, err := s.launch(p)
		if err != nil {
			refused, causes = append(refused, p), append(causes, err)
			continue
		}
		run = append(run, started{p, rn, ms})
	}
	s.startMu.RUnlock()

	for _, r := range run {
		if s.begin(r.p, r.rn, r.ms) == nil && !r.p.rw.dryRun && r.p.owner == nil {
			s.notifier.Notify(r.p.ctx, notifications.NotificationEventJobStarted,
				jobPayload(r.p.seq, r.p.rw.operation, r.p.rw.sources, r.p.rw.destination))
		}
		close(r.rn.launched)
	}
	for i, p := range refused {
		s.refused(p.ctx, p.rw, p.seq, causes[i])
		if !p.free {
			s.release()
		}
	}
}

// release gives back the slot of a transfer that was admitted.
func (s *Service) release() {
	s.promote(func() []*pending { return s.queue.leave() })
}

// wait says that p waits for its turn, unless it was stopped while it was being queued. The
// caller holds startMu for reading.
func (s *Service) wait(p *pending) {
	var state State
	err := s.db.R.QueryRowContext(p.ctx, `SELECT state FROM transfers WHERE id = ?`, p.rw.id).Scan(&state)
	if err == nil && state != StateQueued {
		s.unqueue(p.rw.id)
		return
	}
	s.changed(p.rw.id, StateQueued, p.rw.operation, p.rw.sources, p.rw.destination)
	s.log.InfoContext(p.ctx, "transfer queued", "seq", p.seq)
}

// unqueue takes a transfer out of the queue and records its end, without it having run.
func (s *Service) unqueue(id string) bool {
	s.mu.Lock()
	p, ok := s.queue.remove(id)
	s.mu.Unlock()
	if ok {
		s.ends.Add(1)
		go s.drop(p)
	}
	return ok
}

// drop records the end of a transfer that left the queue without running. Its row already says
// stopped or interrupted.
func (s *Service) drop(p *pending) {
	defer s.ends.Done()
	ctx, id := p.ctx, p.rw.id
	defer s.forget(id)
	fallback := StateStopped
	if s.stopping.Load() {
		fallback = StateInterrupted
	}
	s.keepSkips(p)
	var final State
	err := s.retryEnd(ctx, func() error {
		var err error
		final, err = s.endRow(ctx, id, fallback, i18n.Text{}, true)
		return err
	})
	if err != nil {
		s.log.ErrorContext(ctx, "recording the end of a waiting transfer", "error", err)
	}
	if final == "" {
		s.mu.Lock()
		delete(s.owners, id)
		s.mu.Unlock()
		return
	}
	s.said(ctx, id, final, 0, false)
	s.retain(ctx)
}

// keepSkips records the items that were removed from a transfer that never ran, so that a resume
// after an update leaves them out.
func (s *Service) keepSkips(p *pending) {
	skipped := p.board.State().Skipped
	if len(skipped) == 0 {
		return
	}
	left := ""
	if s.stopping.Load() {
		left = i18n.Save(context.Canceled)
	}
	out := outcome{V: outcomeVersion, Errors: make([]string, len(p.rw.plan.Steps))}
	for i := range out.Errors {
		if slices.Contains(skipped, strconv.Itoa(i)) {
			out.Skipped = append(out.Skipped, i)
		} else {
			out.Errors[i] = left
		}
	}
	// The files of a split folder are named by their step's number and their path.
	files := map[int][]string{}
	for _, id := range skipped {
		step, remote, isFile := strings.Cut(id, "/")
		if i, err := strconv.Atoi(step); isFile && err == nil {
			files[i] = append(files[i], remote)
			out.Removed++
		}
	}
	for i, f := range files {
		out.except(i, f)
	}
	raw, err := json.Marshal(out)
	if err == nil {
		err = s.db.Write(p.ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(p.ctx, `UPDATE transfers SET job_output = ?
				WHERE id = ? AND ended_ms IS NULL`, string(raw), p.rw.id)
			return err
		})
	}
	if err != nil {
		s.log.ErrorContext(p.ctx, "recording a waiting transfer's removed items", "error", err)
	}
}

// StopWaiting stops a transfer only while it waits for its turn: a running one goes on. It
// reports whether it stopped it.
func (s *Service) StopWaiting(ctx context.Context, id string) (bool, error) {
	s.mu.Lock()
	p, ok := s.queue.remove(id)
	s.mu.Unlock()
	if !ok {
		return false, nil
	}
	s.ends.Add(1)
	defer func() { go s.drop(p) }()
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE transfers SET state = 'stopped'
			WHERE id = ? AND state = 'queued'`, id)
		return err
	})
	if err != nil {
		return false, fmt.Errorf("stopping a waiting transfer: %w", err)
	}
	s.changed(id, StateStopped, p.rw.operation, p.rw.sources, p.rw.destination)
	return true, nil
}

// QueueMove says where to move a waiting transfer among the waiting ones.
type QueueMove string

const (
	MoveTop    QueueMove = "top"
	MoveUp     QueueMove = "up"
	MoveDown   QueueMove = "down"
	MoveBottom QueueMove = "bottom"
)

func (m QueueMove) valid() bool {
	return m == MoveTop || m == MoveUp || m == MoveDown || m == MoveBottom
}

// Move changes when a waiting transfer gets its turn. A move past either end changes nothing.
// The order is kept in memory only.
func (s *Service) Move(id string, to QueueMove) error {
	if !to.valid() {
		return fmt.Errorf("unknown move %q", to)
	}
	if s.stopping.Load() {
		return ErrShuttingDown
	}
	s.mu.Lock()
	p, moved, ok := s.queue.move(id, to)
	s.mu.Unlock()
	if !ok {
		return ErrNotWaiting
	}
	if moved {
		_ = s.keep(context.Background())
		// Every waiting transfer's place is read again with it.
		s.changed(id, StateQueued, p.rw.operation, p.rw.sources, p.rw.destination)
	}
	return nil
}

// StartNow starts a waiting transfer at once, beyond the limit, even when it is held or the
// queue is paused. Until the running ones are
// below the limit again, no other one gets a turn. A failure to start is recorded on the
// transfer, as it is for one whose turn came.
func (s *Service) StartNow(id string) error {
	found := false
	s.promote(func() []*pending {
		p, ok := s.queue.force(id)
		if !ok {
			return nil
		}
		letGo(p.board)
		found = true
		return []*pending{p}
	})
	switch {
	case found:
		_ = s.keep(context.Background())
		return nil
	case s.stopping.Load():
		return ErrShuttingDown
	}
	return ErrNotWaiting
}
