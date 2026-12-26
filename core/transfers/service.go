package transfers

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rclone/rclone/fs/accounting"
	"github.com/rclone/rclone/fs/rc/jobs"

	"github.com/rclone/rclone-ui/core/bus"
	"github.com/rclone/rclone-ui/core/db"
	"github.com/rclone/rclone-ui/core/errs"
	"github.com/rclone/rclone-ui/core/i18n"
	"github.com/rclone/rclone-ui/core/internal/ids"
	"github.com/rclone/rclone-ui/core/internal/syncx"
	"github.com/rclone/rclone-ui/core/logs"
	"github.com/rclone/rclone-ui/core/notifications"
	"github.com/rclone/rclone-ui/core/operations"
	"github.com/rclone/rclone-ui/core/rclone"
)

const (
	launchGrace = time.Second
	// rclone's default is 100, which a fast copy of small files can exceed in one second.
	//
	// rclone's bisync lifts the cap of its stats group for each of its copies, so that its
	// graceful shutdown on an exit signal has every file (cmd/bisync/queue.go). The app turns
	// rclone's signal handling off (core.Start), so that shutdown never runs here, and each tick
	// puts the cap back (capCompleted).
	maxCompleted = 2000
	keepEnded    = 500
	shutdownWait = 5 * time.Second
	// resumeOrderKey is the meta row that older builds saved the waiting order in, at a shutdown
	// that resumes.
	resumeOrderKey = "transfers.resumeOrder"
)

var endRetries = []time.Duration{
	time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second, 30 * time.Second,
}

var (
	ErrShuttingDown = errs.Unavailable(errs.New("the app is shutting down"))
	ErrNotFound     = errs.NotFound("transfer", "No such transfer")
	ErrNotRunning   = errs.New("This transfer is not running")
	ErrNotWaiting   = errs.New("This transfer is no longer waiting")
	ErrNotEnded     = errs.New("Only the failed items of a transfer that has ended can be retried")
	ErrNoRetry      = errs.New("Nothing to retry")
)

type Options struct {
	DB         *db.DB
	Bus        *bus.Bus
	Notifier   notifications.Notifier
	Run        syncx.Runner
	Now        func() time.Time
	Executable string
	Ended      func(Transfer)
}

type Service struct {
	db       *db.DB
	bus      *bus.Bus
	notifier notifications.Notifier
	run      syncx.Runner
	now      func() time.Time
	exe      string
	log      *slog.Logger

	interrupted atomic.Int64

	startMu  sync.RWMutex
	stopping atomic.Bool

	endWaits     []time.Duration
	shutdown     chan struct{}
	shutdownOnce sync.Once

	mu      sync.Mutex
	queue   queue[*pending]
	running map[string]*running
	// open has every recorded transfer that hasn't ended, with its board.
	open   map[string]*pending
	paused bool
	// savedOrder is the waiting order as it was last kept, and ticks counts towards the next write.
	savedOrder string
	ticks      int
	// pauseUnsaved is set while the pause as it is isn't written, unsaved while any of the queue
	// isn't, and retrying while it is being tried again.
	pauseUnsaved, unsaved, retrying bool
	// wholeFolders keeps the folders of new transfers as one item each.
	wholeFolders bool
	ticking      bool
	onEnded      func(Transfer)
	owners       map[string]Owner

	ends sync.WaitGroup

	snapshotted func()
	inserted    func(id string)
	reported    func(id string)
}

type running struct {
	id, group string
	seq       int64
	operation operations.Operation
	dryRun    bool
	plan      operations.Plan
	rec       *operations.Record
	stats     counters
	job       *jobs.Job
	ranOut    *atomic.Bool
	owner     Owner
	watcher   bool

	ended     chan struct{}
	launchErr string
	launched  chan struct{}
	quiet     bool
	free      bool
	cleared   chan struct{}

	prev map[fileKey]int64
	live *bus.TransferProgress
	// stoodIn counts the ticks in a row that showed the last speed (see steadySpeed).
	stoodIn int
	// atStop is what was known when the job was stopped, guarded by Service.mu. A tick after
	// that sees steps that have settled, which looks like a known total.
	atStop *bus.TransferProgress

	board     *operations.Board
	startedMS int64
	// parked is set while the transfer is idle and has given its slot back, and left once it has
	// ended and takes none. Both are guarded by Service.mu.
	parked, left bool
	// counted is what transfers.pending last reported.
	counted operations.Counts
	// finishing is since when each file in progress has been finishing.
	finishing map[string]int64
	// listedWaiting is what transfers.pending last reported of a sync's waiting files.
	listedWaiting waitingMark
}

type fileKey struct{ srcFs, name, what string }

type Owner interface {
	Quiet(state State, errText string, s *Summary) bool
	Ended(t Transfer)
}

func (rn *running) ranOutAlone() bool { return rn.ranOut != nil && rn.ranOut.Load() }

func New(o Options) *Service {
	s := &Service{
		db: o.DB, bus: o.Bus, notifier: o.Notifier, run: o.Run, now: o.Now, exe: o.Executable, onEnded: o.Ended,
		log:      logs.Logger(logs.CompTransfers, ""),
		running:  map[string]*running{},
		open:     map[string]*pending{},
		owners:   map[string]Owner{},
		endWaits: endRetries,
		shutdown: make(chan struct{}),
		paused:   loadPaused(o.DB),
	}
	if s.now == nil {
		s.now = time.Now
	}
	if s.exe == "" {
		s.exe, _ = os.Executable()
	}
	// Board.Idle is true of a board that hasn't run when it would have nothing to do now.
	s.queue.blocked = func(p *pending) bool { return p.board.Idle() }
	return s
}

type Spec struct {
	Form        operations.Form
	Plan        *operations.Plan
	Sources     []string
	Destination string
	DryRun      bool
	Origin      Origin
	Preset      *operations.Form
	RetryOf     string
	Owner       Owner
	// Ready runs when the transfer's turn comes, before its plan, if it had to wait: it
	// repeats a check that was made before Start and may no longer hold. Its error fails the
	// transfer.
	Ready func(context.Context) error
	// moving has what the transfer being retried saw of the files that it moved, by the items of
	// this one.
	moving map[string]operations.Seen
	// noWait returns without waiting for a launch error.
	noWait bool
}

type Started struct {
	ID  string `json:"id"`
	Seq int64  `json:"seq"`
}

type row struct {
	id, destination string
	operation       operations.Operation
	sources         []string
	dryRun          bool
	args, preset    json.RawMessage
	plan            operations.Plan
	retryOf         string
	origin          Origin
}

func (s *Service) Start(ctx context.Context, r Spec) (Started, error) {
	if s.stopping.Load() {
		return Started{}, ErrShuttingDown
	}
	if o, ok := ctx.Value(originKey{}).(Origin); ok && (r.Origin.Kind == OriginPage || r.Origin.Kind == OriginCommander) {
		r.Origin = o
	}
	if r.RetryOf == "" && !r.Origin.Kind.valid() {
		return Started{}, fmt.Errorf("unknown origin %q", r.Origin.Kind)
	}
	rw, err := s.prepare(ctx, r)
	if err != nil {
		return Started{}, err
	}
	// A bisync without a baseline aborts at once and changes nothing. It doesn't wait, so that
	// Start still answers with that error, which the pages act on. This lists no files, but it
	// opens both remotes, so it happens before the lock that a shutdown waits for.
	s.mu.Lock()
	limited := s.queue.limit > 0 || s.paused
	s.mu.Unlock()
	over := limited && rw.plan.NeedsBaseline(ctx)
	s.startMu.RLock()
	held := true
	release := func() {
		if held {
			held = false
			s.startMu.RUnlock()
		}
	}
	defer release()
	if s.stopping.Load() {
		return Started{}, ErrShuttingDown
	}
	rw.id = newID(s.now())
	seq, err := s.insert(ctx, rw)
	if err != nil {
		return Started{}, fmt.Errorf("recording the transfer: %w", err)
	}
	owner := r.Owner
	if r.RetryOf != "" {
		owner = nil
	}
	if owner != nil {
		s.mu.Lock()
		s.owners[rw.id] = owner
		s.mu.Unlock()
	}
	if s.inserted != nil {
		s.inserted(rw.id)
	}
	started := Started{ID: rw.id, Seq: seq}
	asked := ctx
	ctx = logs.With(context.WithoutCancel(ctx), logs.Transfer(rw.id), logs.StatsGroup(groupOf(rw.id)),
		logs.Operation(string(rw.operation)))
	p := &pending{
		ctx: ctx, rw: rw, seq: seq, owner: owner, ready: r.Ready,
		quiet: r.Form.Operation == operations.OperationRename || r.Form.Operation == operations.OperationDeleteFolder ||
			r.Form.Operation == operations.OperationDeleteEntries,
		free: unlimited(rw.plan), board: operations.NewBoard(rw.plan),
	}
	if over {
		p.board.Start([]string{"0"})
	}

	if r.moving != nil && keepable(p) {
		p.journaled = true
		p.board.SetJournal(s.newJournal(rw.id, r.moving))
		if err := s.db.Write(ctx, func(tx *sql.Tx) error {
			for item, seen := range r.moving {
				if err := keepMoving(ctx, tx, rw.id, item, seen); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			s.log.WarnContext(ctx, "noting the files that had been moved", "error", err)
		}
	}

	// The board takes the pause under the lock that SetPaused holds, so none slips past it.
	s.mu.Lock()
	if s.wholeFolders {
		p.board.KeepFolders()
	}
	p.board.SetPaused(s.paused)
	s.open[rw.id] = p
	now := p.free || s.queue.enter(rw.id, p, over)
	p.waited = !now
	if !now {
		s.readSizes(p)
	}
	s.mu.Unlock()
	if !now {
		s.wait(p)
		return started, nil
	}

	startedMS := s.now().UnixMilli()
	rn, err := s.launch(p)
	if err != nil {
		release()
		s.refused(ctx, rw, seq, err)
		if !p.free {
			s.release()
		}
		return started, err
	}
	defer close(rn.launched)
	release()

	if err := s.begin(p, rn, startedMS); err != nil {
		return started, fmt.Errorf("recording the transfer's start: %w", err)
	}
	if r.noWait {
		return started, nil
	}

	select {
	case <-rn.ended:
	case <-time.After(launchGrace):
	case <-asked.Done():
	}
	launchErr := ""
	select {
	case <-rn.ended:
		launchErr = rn.launchErr
		rn.quiet = rn.quiet || (launchErr != "" && asked.Err() == nil)
	default:
	}
	if launchErr == "" && !rw.dryRun && owner == nil {
		s.notifier.Notify(ctx, notifications.NotificationEventJobStarted, jobPayload(seq, rw.operation, rw.sources, rw.destination))
	}
	if launchErr != "" {
		return started, errors.New(launchErr)
	}
	return started, nil
}

func (s *Service) prepare(ctx context.Context, r Spec) (row, error) {
	rw := row{
		operation: operations.RecordedOperation(r.Form.Operation), sources: r.Sources,
		destination: r.Destination, dryRun: r.DryRun, retryOf: r.RetryOf,
	}
	if r.Plan != nil {
		rw.plan = *r.Plan
	} else {
		plan, err := operations.BuildPlan(ctx, r.Form)
		if err != nil {
			return row{}, err
		}
		rw.plan = plan
		if rw.sources == nil {
			rw.sources, rw.destination = r.Form.Ends()
		}
		if rw.args, err = r.Form.MarshalArgs(); err != nil {
			return row{}, err
		}
	}
	if err := rw.plan.Check(); err != nil {
		return row{}, fmt.Errorf("the transfer's plan: %w", err)
	}
	if !operations.IsRecordedOperation(rw.operation) {
		return row{}, fmt.Errorf("unknown operation %q", r.Form.Operation)
	}
	rw.plan = rw.plan.NoteMounts()
	preset := r.Preset

	switch {
	case r.RetryOf != "":
		of, err := s.inherited(ctx, r.RetryOf)
		if err != nil {
			return row{}, err
		}
		rw.args, rw.preset, rw.dryRun, rw.origin = of.args, of.preset, of.dryRun, of.origin
	default:
		rw.origin = r.Origin
	}
	if rw.sources == nil {
		rw.sources = []string{}
	}
	if rw.dryRun || rw.plan.DryRun() {
		rw.dryRun = true
		rw.plan = rw.plan.WithDryRun()
		preset = withoutDryRun(preset)
	}
	if r.RetryOf == "" && preset != nil {
		raw, err := json.Marshal(preset)
		if err != nil {
			return row{}, err
		}
		rw.preset = raw
	}
	return rw, nil
}

func (s *Service) inherited(ctx context.Context, id string) (row, error) {
	var (
		of                     row
		args, preset, originID sql.NullString
		originName             sql.NullString
	)
	err := s.db.R.QueryRowContext(ctx, `SELECT args, preset, is_dry_run, origin_kind, origin_id,
		origin_name FROM transfers WHERE id = ?`, id).
		Scan(&args, &preset, &of.dryRun, &of.origin.Kind, &originID, &originName)
	if errors.Is(err, sql.ErrNoRows) {
		return row{}, ErrNotFound
	}
	if err != nil {
		return row{}, err
	}
	if args.Valid {
		of.args = json.RawMessage(args.String)
	}
	if preset.Valid {
		of.preset = json.RawMessage(preset.String)
	}
	of.origin.ID, of.origin.Name = originID.String, originName.String
	return of, nil
}

func (s *Service) forget(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.open, id)
}

func groupOf(id string) string { return "transfer/" + id }

func newID(now time.Time) string {
	return fmt.Sprintf("%d-%s", now.UnixMilli(), ids.Hex(3))
}

func nullable[T ~string | ~[]byte](v T) any {
	if len(v) == 0 {
		return nil
	}
	return string(v)
}

func (s *Service) insert(ctx context.Context, rw row) (int64, error) {
	var seq int64
	err := s.db.Write(ctx, func(tx *sql.Tx) (err error) {
		seq, err = s.insertRow(ctx, tx, rw)
		return err
	})
	return seq, err
}

func (s *Service) insertRow(ctx context.Context, tx *sql.Tx, rw row) (seq int64, err error) {
	sources, err := json.Marshal(rw.sources)
	if err != nil {
		return 0, err
	}
	request, err := json.Marshal(rw.plan)
	if err != nil {
		return 0, err
	}
	err = tx.QueryRowContext(ctx, `INSERT INTO transfers (id, seq, created_ms, state,
			operation, sources, destination, is_dry_run, origin_kind, origin_id, origin_name, args,
			preset, request, stats_group, retry_of)
			VALUES (?, (SELECT COALESCE(MAX(seq), 0) + 1 FROM transfers), ?, 'queued', ?, ?, ?, ?,
			?, ?, ?, ?, ?, ?, ?, ?) RETURNING seq`,
		rw.id, s.now().UnixMilli(), rw.operation, string(sources), nullable(rw.destination),
		rw.dryRun, rw.origin.Kind, nullable(rw.origin.ID), nullable(rw.origin.Name),
		nullable(rw.args), nullable(rw.preset), string(request), groupOf(rw.id),
		nullable(rw.retryOf)).Scan(&seq)
	return seq, err
}

func (s *Service) markRunning(ctx context.Context, id string, startedMS int64) (State, error) {
	var state State
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `UPDATE transfers SET started_ms = ?,
			state = CASE WHEN state = 'queued' THEN 'running' ELSE state END
			WHERE id = ? RETURNING state`, startedMS, id).Scan(&state)
	})
	return state, err
}

func (s *Service) refused(ctx context.Context, rw row, seq int64, cause error) {
	s.forget(rw.id)
	group := groupOf(rw.id)
	ended, errText := stateOf(textOf(cause), outcome{})
	var state State
	err := s.retryWith(ctx, s.endWaits[:min(1, len(s.endWaits))], func() error {
		var err error
		state, err = s.endRow(ctx, rw.id, ended, errText, true)
		return err
	})
	if err != nil {
		s.log.ErrorContext(ctx, "recording a refused transfer", "error", err)
	}
	rclone.DeleteGroup(ctx, group)
	s.log.WarnContext(ctx, "transfer refused", "seq", seq, "error", cause)
	if state == "" {
		s.mu.Lock()
		delete(s.owners, rw.id)
		s.mu.Unlock()
		return
	}
	s.said(ctx, rw.id, state, 0, false)
	s.retain(ctx)
}

func (s *Service) endRow(ctx context.Context, id string, state State, errText i18n.Text, keepStop bool) (State, error) {
	var final State
	open := s.stays(id)
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, `UPDATE transfers SET
			ended_ms = CASE WHEN ? AND state = 'interrupted' THEN NULL ELSE ? END,
			error = CASE WHEN state = 'interrupted' OR (state = 'stopped' AND ?) THEN error ELSE ? END,
			state = CASE WHEN state = 'interrupted' OR (state = 'stopped' AND ?) THEN state ELSE ? END
			WHERE id = ? AND ended_ms IS NULL RETURNING state`,
			open, s.now().UnixMilli(), keepStop, nullable(saveText(errText)), keepStop, state, id).Scan(&final)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		return forgetBoard(ctx, tx, id, final)
	})
	return final, err
}

func (s *Service) retryEnd(ctx context.Context, write func() error) error {
	return s.retryWith(ctx, s.endWaits, write)
}

func (s *Service) retryWith(ctx context.Context, waits []time.Duration, write func() error) error {
	for i := 0; ; i++ {
		err := write()
		if err == nil || i == len(waits) || s.stopping.Load() {
			return err
		}
		s.log.WarnContext(ctx, "writing a transfer's end; trying again", "in", waits[i], "error", err)
		s.sleep(waits[i])
	}
}

func (s *Service) sleep(d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
	case <-s.shutdown:
	}
}

func (s *Service) finish(rn *running) {
	defer s.ends.Done()
	// Deferred after Done, so it runs before it: the next transfer is counted in ends first.
	if !rn.free {
		defer s.promote(func() []*pending {
			rn.left = true
			if rn.parked {
				return s.queue.admit()
			}
			return s.queue.leave()
		})
	}
	ctx := logs.With(context.Background(), logs.Transfer(rn.id), logs.StatsGroup(rn.group),
		logs.Operation(string(rn.operation)), logs.Job(rn.job.ID))
	job := rn.job // its fields are final, because OnFinish runs after the job's finish() sets them
	out := outcomeOf(rn.rec)
	output, err := json.Marshal(out)
	if err != nil {
		output = nil
	}
	state, errText := stateOf(words(job.Error), out)
	s.mu.Lock()
	live := cmp.Or(rn.atStop, rn.live)
	// With a group per folder, what rclone counted of a completed transfer is its total. The last
	// tick may still have had a file that rclone then found to be at the destination.
	if state == StateCompleted && len(rn.rec.StepStats()) > 0 {
		live = nil
	}
	summary := endSummary(summaryOf(rn.stats, job.Duration), live, state)
	s.mu.Unlock()
	// rclone counts by name, so it misses one of two copied folders' files that have the same.
	// The board has each file of a split folder, but none of a folder that ran as one.
	if _, whole := rn.board.WholeFolders(); whole == 0 {
		summary.Transfers = max(summary.Transfers, int64(rn.board.Copied()))
	}
	finalStats, _ := json.Marshal(summary)
	snaps := rn.stats.Transferred()
	failures, failedAll := rn.rec.Failures()
	if failedAll > len(failures) {
		s.log.InfoContext(ctx, "a sync's failures past the ledger's cap are not kept", "failed", failedAll, "kept", len(failures))
	}
	stepOf := stepMatcher(rn.plan, rn.rec.Steps())
	keepStop := !rn.ranOutAlone()

	var dropped Transfer
	end := endOf{
		snaps: snaps, failures: failures, stepOf: stepOf, finalStats: finalStats, output: output,
		errText: errText, state: state, keepStop: keepStop,
		dropIdle:  rn.owner != nil && rn.owner.Quiet(state, errText.String(), &summary),
		dropped:   &dropped,
		leaveOpen: s.stays(rn.id),
	}
	var final State
	err = s.retryEnd(ctx, func() error {
		var st State
		dropped = Transfer{}
		err := s.db.Write(ctx, func(tx *sql.Tx) error { return s.writeEnd(ctx, tx, rn.id, &st, end) })
		if err == nil {
			final = st
		}
		return err
	})
	if err != nil {
		s.log.ErrorContext(ctx, "recording a transfer's end; recording it without its files", "error", err)
		if final, err = s.endRow(ctx, rn.id, state, errText, keepStop); err != nil {
			s.log.ErrorContext(ctx, "recording a transfer's end", "error", err)
		}
	}
	s.mu.Lock()
	delete(s.running, rn.id)
	delete(s.open, rn.id)
	s.mu.Unlock()
	rn.rec.DropStats(ctx)
	rclone.DeleteGroup(ctx, rn.group)

	if final == StateFailed {
		rn.launchErr = launchError(job.Error, rn.plan, out)
	}
	close(rn.ended)
	<-rn.launched
	if final == "" {
		s.mu.Lock()
		delete(s.owners, rn.id)
		s.mu.Unlock()
		return
	}
	if dropped.ID != "" {
		s.log.InfoContext(ctx, "transfer ended quietly; dropped", "seq", rn.seq)
		s.saidDropped(dropped)
		return
	}
	s.log.InfoContext(ctx, "transfer ended", "seq", rn.seq, "state", string(final), "error", errText.String())
	s.said(ctx, rn.id, final, summary.DurationMs/1000, !rn.quiet)
	s.retain(ctx)
}

type endOf struct {
	snaps      []accounting.TransferSnapshot
	failures   []operations.Failure
	stepOf     func(accounting.TransferSnapshot) *int
	finalStats []byte
	output     []byte
	errText    i18n.Text
	state      State
	keepStop   bool
	dropIdle   bool
	dropped    *Transfer
	// leaveOpen keeps the row of a transfer that a shutdown interrupts open.
	leaveOpen bool
}

func (s *Service) writeEnd(ctx context.Context, tx *sql.Tx, id string, final *State, e endOf) error {
	if e.dropIdle {
		t, err := scanTransfer(tx.QueryRowContext(ctx, `DELETE FROM transfers
			WHERE id = ? AND ended_ms IS NULL AND state = 'running' RETURNING `+transferCols, id))
		switch {
		case err == nil:
			now := s.now().UnixMilli()
			t.State, t.EndedAt = e.state, &now
			t = t.WithErrorText(e.errText)
			var stats Summary
			if json.Unmarshal(e.finalStats, &stats) == nil {
				t.Stats = &stats
			}
			*e.dropped, *final = t, e.state
			return forgetBoard(ctx, tx, id, e.state)
		case !errors.Is(err, sql.ErrNoRows):
			return err
		}
	}
	m, err := newFileMerger(ctx, tx)
	if err != nil {
		return err
	}
	defer m.close()
	for _, snap := range e.snaps {
		if err := m.add(ctx, id, rowOf(snap, e.stepOf)); err != nil {
			return err
		}
	}
	for _, f := range e.failures {
		if err := m.add(ctx, id, loggedRow(f)); err != nil {
			return err
		}
	}
	if err := m.trim(ctx); err != nil {
		return err
	}
	err = tx.QueryRowContext(ctx, `UPDATE transfers SET
		ended_ms = CASE WHEN ? AND state = 'interrupted' THEN NULL ELSE ? END, final_stats = ?,
		job_output = ?,
		error = CASE WHEN state = 'interrupted' OR (state = 'stopped' AND ?) THEN error ELSE ? END,
		state = CASE WHEN state = 'interrupted' OR (state = 'stopped' AND ?) THEN state ELSE ? END
		WHERE id = ? AND ended_ms IS NULL RETURNING state`,
		e.leaveOpen, s.now().UnixMilli(), string(e.finalStats), nullable(e.output), e.keepStop, nullable(saveText(e.errText)),
		e.keepStop, e.state, id).Scan(final)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return forgetBoard(ctx, tx, id, *final)
}

// DeletedDirs and Renames add their argument and return the total.
func deletesOf(stats counters) int64 { return stats.GetDeletes() + stats.DeletedDirs(0) }

func summaryOf(stats counters, duration float64) Summary {
	return Summary{
		Bytes: stats.GetBytes(), TotalBytes: rclone.StatsOf(stats, true).TotalBytes,
		Transfers: stats.GetTransfers(), Checks: stats.GetChecks(), Errors: stats.GetErrors(),
		Deletes: deletesOf(stats), Renames: stats.Renames(0),
		DurationMs: int64(duration*1000 + 0.5),
	}
}

// endSummary is the summary of a transfer that ended. One that ended early without knowing its
// total has none, so that History doesn't say how far it got.
func endSummary(sum Summary, live *bus.TransferProgress, state State) Summary {
	if state != StateCompleted && live != nil && !live.SizesKnown {
		sum.TotalBytes = 0
		return sum
	}
	return withLiveTotal(sum, live)
}

func withLiveTotal(sum Summary, live *bus.TransferProgress) Summary {
	if live != nil && live.TotalBytes > sum.TotalBytes {
		sum.TotalBytes = live.TotalBytes
	}
	return sum
}

func (s *Service) said(ctx context.Context, id string, state State, durationSeconds int64, desktop bool) {
	if s.reported != nil {
		defer s.reported(id)
	}
	s.mu.Lock()
	owner := s.owners[id]
	delete(s.owners, id)
	s.mu.Unlock()
	t, err := s.get(ctx, id)
	if err != nil {
		s.log.ErrorContext(ctx, "reading an ended transfer", "error", err)
		return
	}
	s.tellEnd(owner, t)
	s.changed(t.ID, t.State, t.Operation, t.Sources, t.Destination)
	if !t.IsDryRun && owner == nil && (state == StateCompleted || state == StateFailed) {
		p := jobPayload(t.Seq, t.Operation, t.Sources, t.Destination)
		p.DurationSeconds = &durationSeconds
		event := notifications.NotificationEventJobCompleted
		if state == StateFailed {
			event, p.Error = notifications.NotificationEventJobFailed, s.FailureText(ctx, t).Local()
		}
		s.notifier.Notify(ctx, event, p)
		if desktop {
			s.toast(ctx, event, t)
		}
	}
}

func (s *Service) tellEnd(owner Owner, t Transfer) {
	if s.onEnded != nil {
		s.onEnded(t)
	}
	if owner != nil {
		owner.Ended(t)
	}
}

func (s *Service) saidDropped(t Transfer) {
	if s.reported != nil {
		defer s.reported(t.ID)
	}
	s.mu.Lock()
	owner := s.owners[t.ID]
	delete(s.owners, t.ID)
	s.mu.Unlock()
	s.tellEnd(owner, t)
	s.changed(t.ID, StateDropped, t.Operation, t.Sources, t.Destination)
}

func (s *Service) toast(ctx context.Context, event notifications.NotificationEvent, t Transfer) {
	title, body := s.ToastText(ctx, t)
	s.notifier.Desktop(ctx, event, jobPayload(t.Seq, t.Operation, t.Sources, t.Destination), notifications.Desktop{
		Title: title, Body: body, Route: "/history?id=" + url.QueryEscape(t.ID), ToastOnly: true,
	})
}

func (s *Service) ToastText(ctx context.Context, t Transfer) (title, body string) {
	failed := 0
	if t.State == StateFailed && t.ID != "" {
		if err := s.db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM transfer_files
			WHERE transfer_id = ? AND outcome = 'failed'`, t.ID).Scan(&failed); err != nil {
			s.log.WarnContext(ctx, "counting a transfer's failed files", "error", err)
		}
	}
	return toastOf(t, failed)
}

func (s *Service) Check(ctx context.Context, f operations.Form) error {
	_, err := s.prepare(ctx, Spec{Form: f})
	return err
}

func (s *Service) Script(ctx context.Context, f operations.Form, goos, config string) (operations.Script, error) {
	p, err := s.prepare(ctx, Spec{Form: f})
	if err != nil {
		return operations.Script{}, err
	}
	return p.plan.Script(s.exe, goos, config)
}

func (s *Service) Landings(ctx context.Context, f operations.Form) ([]operations.Landing, error) {
	p, err := s.prepare(ctx, Spec{Form: f})
	if err != nil {
		return nil, err
	}
	return p.plan.Landings, nil
}

func toastOf(t Transfer, failedFiles int) (title, body string) {
	sources := make([]string, len(t.Sources))
	for i, src := range t.Sources {
		sources[i] = logs.Redact(src)
	}
	from := strings.Join(sources, ", ")
	if len(sources) > 2 {
		n := len(sources) - 2
		// i18n: A transfer's sources in a notification: the first two, then how many more there are.
		from = i18n.N("%s and %d more", "%s and %d more", n, strings.Join(sources[:2], ", "), n)
	}
	to := logs.Redact(t.Destination)
	what := from
	switch {
	case from == "":
		what = to
	case to != "":
		what = from + " → " + to
	}
	if t.State != StateFailed {
		return finishedTitle(t.Operation), what
	}
	title = failedTitle(t.Operation)
	if failedFiles > 0 {
		return title, failedFilesText(t.Operation, failedFiles, from, to)
	}
	errText := logs.Redact(t.ErrorText().Local())
	switch {
	case what == "":
		return title, errText
	case errText == "":
		return title, what
	}
	// i18n: A failed transfer's notification: its sources and destination, and the error.
	return title, i18n.T("%s — %s", what, errText)
}

func finishedTitle(operation operations.Operation) string {
	switch operation {
	case operations.OperationCopy:
		return i18n.T("Copy finished")
	case operations.OperationMove:
		return i18n.T("Move finished")
	case operations.OperationSync:
		return i18n.T("Sync finished")
	case operations.OperationBisync:
		return i18n.T("Bisync finished")
	case operations.OperationDelete:
		return i18n.T("Delete finished")
	case operations.OperationPurge:
		return i18n.T("Purge finished")
	case operations.OperationDownload:
		return i18n.T("Download finished")
	case operations.OperationCleanup:
		// i18n: A notification's title: emptying a remote's trash has finished.
		return i18n.T("Cleanup finished")
	}
	return i18n.T("Transfer finished")
}

func failedTitle(operation operations.Operation) string {
	switch operation {
	case operations.OperationCopy:
		return i18n.T("Copy failed")
	case operations.OperationMove:
		return i18n.T("Move failed")
	case operations.OperationSync:
		return i18n.T("Sync failed")
	case operations.OperationBisync:
		return i18n.T("Bisync failed")
	case operations.OperationDelete:
		return i18n.T("Delete failed")
	case operations.OperationPurge:
		return i18n.T("Purge failed")
	case operations.OperationDownload:
		return i18n.T("Download failed")
	case operations.OperationCleanup:
		// i18n: A notification's title: emptying a remote's trash has failed.
		return i18n.T("Cleanup failed")
	}
	return i18n.T("Transfer failed")
}

func failedFilesText(operation operations.Operation, n int, from, to string) string {
	atLeast := n >= maxFailed
	if atLeast {
		n = maxFailed
	}
	if to == "" {
		switch operation {
		case operations.OperationDelete, operations.OperationPurge:
			if atLeast {
				return i18n.N("At least %d file couldn't be deleted from %s", "At least %d files couldn't be deleted from %s", n, n, from)
			}
			return i18n.N("%d file couldn't be deleted from %s", "%d files couldn't be deleted from %s", n, n, from)
		case operations.OperationCleanup:
			if atLeast {
				return i18n.N("At least %d file couldn't be cleaned up from %s", "At least %d files couldn't be cleaned up from %s", n, n, from)
			}
			return i18n.N("%d file couldn't be cleaned up from %s", "%d files couldn't be cleaned up from %s", n, n, from)
		}
		if atLeast {
			return i18n.N("At least %d file couldn't be copied from %s", "At least %d files couldn't be copied from %s", n, n, from)
		}
		return i18n.N("%d file couldn't be copied from %s", "%d files couldn't be copied from %s", n, n, from)
	}
	switch operation {
	case operations.OperationMove:
		if atLeast {
			return i18n.N("At least %d file couldn't be moved to %s", "At least %d files couldn't be moved to %s", n, n, to)
		}
		return i18n.N("%d file couldn't be moved to %s", "%d files couldn't be moved to %s", n, n, to)
	case operations.OperationBisync:
		if atLeast {
			return i18n.N("At least %d file couldn't be synced to %s", "At least %d files couldn't be synced to %s", n, n, to)
		}
		return i18n.N("%d file couldn't be synced to %s", "%d files couldn't be synced to %s", n, n, to)
	case operations.OperationDownload:
		if atLeast {
			return i18n.N("At least %d file couldn't be downloaded to %s", "At least %d files couldn't be downloaded to %s", n, n, to)
		}
		return i18n.N("%d file couldn't be downloaded to %s", "%d files couldn't be downloaded to %s", n, n, to)
	}
	if atLeast {
		return i18n.N("At least %d file couldn't be copied to %s", "At least %d files couldn't be copied to %s", n, n, to)
	}
	return i18n.N("%d file couldn't be copied to %s", "%d files couldn't be copied to %s", n, n, to)
}

func jobPayload(seq int64, operation operations.Operation, sources []string, destination string) notifications.Job {
	return notifications.Job{JobID: seq, Operation: string(operation), Sources: sources, Destination: destination}
}

func (s *Service) changed(id string, state State, operation operations.Operation, sources []string, destination string) {
	s.bus.Publish(bus.TransfersChanged, bus.TransfersChangedData{
		ID: id, State: string(state), Operation: string(operation), Sources: sources, Destination: destination,
	})
}

func (s *Service) retain(ctx context.Context) {
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		// The transfers, and the deletions and others, each have their own limit.
		_, err := tx.ExecContext(ctx, `DELETE FROM transfers WHERE id IN (SELECT id FROM (
			SELECT id, row_number() OVER (PARTITION BY `+isTransferSQL(actionSQL)+`
				ORDER BY ended_ms DESC, id DESC) AS n
			FROM transfers WHERE ended_ms IS NOT NULL AND resume = 0) WHERE n > ?)`, keepEnded)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM meta WHERE key LIKE ? AND NOT `+failedMoves+`
			AND NOT EXISTS (SELECT 1 FROM transfers t WHERE t.ended_ms IS NULL AND meta.key LIKE ? || t.id || '.%')`,
			movingPrefix+"%", movingPrefix, movingPrefix)
		return err
	})
	if err != nil {
		s.log.ErrorContext(ctx, "trimming the transfer ledger", "error", err)
	}
}

func (s *Service) Stop(ctx context.Context, id string) error {
	s.mu.Lock()
	rn := s.running[id]
	s.mu.Unlock()
	if rn != nil && rn.ranOutAlone() {
		return ErrNotRunning
	}
	var (
		operation   operations.Operation
		sources     string
		destination sql.NullString
	)
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `UPDATE transfers SET state = 'stopped'
			WHERE id = ? AND state IN ('queued','running')
			RETURNING operation, sources, destination`, id).Scan(&operation, &sources, &destination)
	})
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotRunning
	}
	if err != nil {
		return err
	}
	s.mu.Lock()
	rn = s.running[id]
	s.mu.Unlock()
	if rn != nil {
		s.stopJob(rn)
	} else {
		s.unqueue(id)
	}
	var srcs []string
	_ = json.Unmarshal([]byte(sources), &srcs)
	s.changed(id, StateStopped, operation, srcs, destination.String)
	return nil
}

// stopJob stops rn's job, and notes first whether its total is known: before the first tick
// nothing else says, and afterwards the board can't.
func (s *Service) stopJob(rn *running) {
	p := progressOf(rn.seq, rn.stats, nil)
	ofBoard(&p, rn.plan, rn.board, false, rn.stats)
	s.mu.Lock()
	if rn.atStop == nil {
		rn.atStop = &p
	}
	s.mu.Unlock()
	rn.job.Stop()
}

func (s *Service) StopAll(ctx context.Context) (int, error) {
	// Nothing that waits starts while the others are being stopped.
	s.mu.Lock()
	s.queue.hold()
	s.mu.Unlock()
	defer s.promote(func() []*pending { return s.queue.unhold() })
	active, err := s.Active(ctx)
	if err != nil {
		return 0, err
	}
	// The queued ones go first, so that none of them starts in the place of one stopped here.
	slices.SortStableFunc(active, func(a, b Transfer) int {
		return cmp.Compare(queuedFirst(a), queuedFirst(b))
	})
	var errs []error
	n := 0
	for _, t := range active {
		switch err := s.Stop(ctx, t.ID); {
		case err == nil:
			n++
		case !errors.Is(err, ErrNotRunning):
			errs = append(errs, err)
		}
	}
	return n, errors.Join(errs...)
}

func queuedFirst(t Transfer) int {
	if t.State == StateQueued {
		return 0
	}
	return 1
}

func (s *Service) Interrupted() int { return int(s.interrupted.Load()) }

func (s *Service) resumeRefused(ctx context.Context, id string, cause error) (Transfer, bool) {
	s.log.WarnContext(ctx, "not resuming a transfer", "transfer", id, "error", cause)
	var marked bool
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE transfers SET state = 'failed', error = ?
			WHERE id = ? AND state = 'interrupted'`,
			// i18n: Why a transfer that was open when the app closed failed at the next start. The value is the reason.
			i18n.SaveText(i18n.M("Couldn't start again: %v", cause)), id)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		marked = n > 0
		return err
	})
	if err != nil {
		s.log.ErrorContext(ctx, "recording a refused resume", "transfer", id, "error", err)
		return Transfer{}, false
	}
	if !marked {
		return Transfer{}, false
	}
	t, err := s.get(ctx, id)
	if err != nil {
		s.log.ErrorContext(ctx, "reading a refused resume", "transfer", id, "error", err)
		return Transfer{}, false
	}
	s.changed(t.ID, t.State, t.Operation, t.Sources, t.Destination)
	return t, !t.IsDryRun
}

// Shutdown stops every transfer. resume is set for an update, and for a logout with "resume" on:
// what is open then goes on at the next start. Otherwise it comes back restored (see keep.go).
func (s *Service) Shutdown(ctx context.Context, resume bool) {
	s.startMu.Lock()
	s.stopping.Store(true)
	s.startMu.Unlock()
	s.shutdownOnce.Do(func() { close(s.shutdown) })
	s.mu.Lock()
	order, _ := s.openOrder()
	opened := maps.Clone(s.open)
	paused := s.paused
	// A waiting transfer that is kept stays open: it has no end to record.
	stays := map[string]bool{}
	for _, id := range s.queue.ids() {
		if p := opened[id]; p != nil && keepable(p) {
			stays[id] = true
		}
	}
	s.mu.Unlock()

	// Everything is kept before the jobs are stopped, which takes their files out of the boards.
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		type open struct {
			id        string
			operation operations.Operation
			origin    OriginKind
		}
		rows, err := tx.QueryContext(ctx, `SELECT id, operation, origin_kind FROM transfers
			WHERE state IN ('queued','running')`)
		if err != nil {
			return err
		}
		all, err := db.Collect(rows, func(r db.Scanner) (open, error) {
			var o open
			err := r.Scan(&o.id, &o.operation, &o.origin)
			return o, err
		})
		if err != nil {
			return err
		}
		raw, err := json.Marshal(order)
		if err != nil {
			return err
		}
		if err := db.SetMeta(ctx, tx, queueOrderKey, string(raw)); err != nil {
			return err
		}
		for _, o := range all {
			again := resume && resumable(o.operation, o.origin)
			if p := opened[o.id]; p != nil && !p.free {
				state := p.board.State()
				// Older builds resume what the column says, and know of no holds.
				clean := !paused && !state.Whole && !state.Restored && len(state.Held)+len(state.Skipped) == 0
				kept, err := marshalKept(state, again && keepable(p))
				if err != nil {
					return err
				}
				if err := db.SetMeta(ctx, tx, boardKeyPrefix+o.id, kept); err != nil {
					return err
				}
				again = again && (clean || !keepable(p))
			}
			query := `UPDATE transfers SET state = 'interrupted', resume = ?
				WHERE id = ? AND state IN ('queued','running')`
			if stays[o.id] {
				query = `UPDATE transfers SET resume = ? WHERE id = ? AND state = 'queued'`
			}
			if _, err := tx.ExecContext(ctx, query, again, o.id); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		s.log.ErrorContext(ctx, "claiming the running transfers", "error", err)
	}
	s.mu.Lock()
	waiting := s.queue.drain()
	s.mu.Unlock()
	for _, p := range waiting {
		if stays[p.rw.id] {
			continue
		}
		s.ends.Add(1)
		go s.drop(p)
	}
	s.mu.Lock()
	toStop := make([]*jobs.Job, 0, len(s.running))
	var removed []*pending
	for id, rn := range s.running {
		toStop = append(toStop, rn.job)
		if p := s.open[id]; p != nil && resume {
			removed = append(removed, p)
		}
	}
	s.mu.Unlock()
	// The end of a job that outlives the wait below is never written. What was removed from
	// its queue is written now, so that the resume after an update leaves it out.
	for _, p := range removed {
		s.keepSkips(p)
	}
	for _, job := range toStop {
		job.Stop()
	}
	if !syncx.Wait(ctx, &s.ends, shutdownWait) {
		s.log.WarnContext(ctx, "transfers still ending after the shutdown's wait")
	}
}

func Resumable(t Transfer) bool {
	return (t.State == StateQueued || t.State == StateRunning) && resumable(t.Operation, t.Origin.Kind)
}

func resumable(operation operations.Operation, origin OriginKind) bool {
	fromPages := origin == OriginPage || origin == OriginCommander || origin == OriginTemplate
	return fromPages && operation != operations.OperationBisync
}

func withoutDryRun(preset *operations.Form) *operations.Form {
	g := preset.Groups()
	if g == nil {
		return preset
	}
	if _, ok := g.Config["dry_run"]; !ok {
		return preset
	}
	raw, err := json.Marshal(preset)
	if err != nil {
		return preset
	}
	var out operations.Form
	if err := json.Unmarshal(raw, &out); err != nil {
		return preset
	}
	delete(out.Groups().Config, "dry_run")
	return &out
}
