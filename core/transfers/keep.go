package transfers

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/rclone/rclone-ui/core/bus"
	"github.com/rclone/rclone-ui/core/db"
	"github.com/rclone/rclone-ui/core/i18n"
	"github.com/rclone/rclone-ui/core/logs"
	"github.com/rclone/rclone-ui/core/notifications"
	"github.com/rclone/rclone-ui/core/operations"
)

// What the queue still has to do is kept in the meta table, so that it comes back after the app is
// closed or killed. A transfer's plan is already in its row. Its board's state, the global pause
// and the waiting order go beside it.
//
// After an update, and a logout with "resume" on, the transfers go on. After a quit or a crash
// they come back restored: nothing starts until the user resumes it.
//
// A transfer goes on by itself only when it is certain that no other build of the app has run
// since the shutdown that said so. Every build ends each row that it finds open, so a shutdown
// leaves open the rows of what it keeps, also of the ones that ran. A row that has been ended has
// been dealt with, and stays ended.
const (
	boardKeyPrefix = "transfers.board."
	pausedKey      = "transfers.paused"
	queueOrderKey  = "transfers.queueOrder"
	// keepEvery is how many ticks pass between two writes of what has changed by itself.
	keepEvery = 5
)

// keptBoard is what is kept for one open transfer.
type keptBoard struct {
	operations.BoardState
	// Continue is set by a shutdown that the transfer is to go on after. A row whose resume
	// column says so is resumed by older builds too, which know no holds, so the column is only
	// set when nothing is held or removed.
	Continue bool `json:"continue,omitempty"`
	// Open says that the row was left open with this, so that only another build can have ended it.
	Open bool `json:"open,omitempty"`
}

func marshalKept(state operations.BoardState, cont bool) (string, error) {
	raw, err := json.Marshal(keptBoard{BoardState: state, Continue: cont, Open: true})
	return string(raw), err
}

// stays reports whether the row of an open transfer is left open by the shutdown that stops it.
func (s *Service) stays(id string) bool {
	if !s.stopping.Load() {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.open[id]
	return p != nil && keepable(p)
}

// keepable reports whether p's queue is kept over a restart. Watchers', schedules' and agents'
// runs start again by their own rules, and a delete, rename or cleanup can't be held, so none
// waits for later.
func keepable(p *pending) bool { return !p.free && resumable(p.rw.operation, p.rw.origin.Kind) }

// loadPaused reads the pause. A pause that can't be read is taken to be on.
func loadPaused(d *db.DB) bool {
	if d == nil {
		return false
	}
	var v string
	err := d.R.QueryRow(`SELECT value FROM meta WHERE key = ?`, pausedKey).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return false
	}
	return err != nil || v != "0"
}

// keep writes the boards that changed, of the open transfers, the waiting order, and the pause if
// it was changed. A shutdown writes them itself, before it stops the jobs, and nothing is written
// after that: stopping a job takes its files out of the board. What can't be written is said to be
// unsaved, and tried again.
func (s *Service) keep(ctx context.Context) error {
	written := map[*pending]string{}
	order, pause := "", false
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		clear(written)
		order, pause = "", false
		if s.stopping.Load() {
			return nil
		}
		s.mu.Lock()
		ids, _ := s.openOrder()
		var all []*pending
		for _, id := range ids {
			all = append(all, s.open[id])
		}
		last := s.savedOrder
		saved := make([]string, len(all))
		for i, p := range all {
			saved[i] = p.saved
		}
		paused, dirty := s.paused, s.pauseUnsaved
		s.mu.Unlock()
		if dirty {
			v := "0"
			if paused {
				v = "1"
			}
			if err := db.SetMeta(ctx, tx, pausedKey, v); err != nil {
				return err
			}
			pause = true
		}
		for i, p := range all {
			// Also of one that doesn't come back: its removals are remembered for a retry.
			if p.free {
				continue
			}
			raw, err := marshalKept(p.board.State(), false)
			if err != nil {
				return err
			}
			if raw == saved[i] {
				continue
			}
			if err := keepBoard(ctx, tx, p.rw.id, raw); err != nil {
				return err
			}
			written[p] = raw
		}
		raw, err := json.Marshal(ids)
		if err != nil || string(raw) == last {
			return err
		}
		order = string(raw)
		return db.SetMeta(ctx, tx, queueOrderKey, order)
	})
	if err != nil {
		s.log.ErrorContext(ctx, "keeping the queue", "error", err)
		s.saveFailed(true)
		return err
	}
	if s.stopping.Load() {
		return nil
	}
	s.mu.Lock()
	for p, raw := range written {
		p.saved = raw
	}
	if order != "" {
		s.savedOrder = order
	}
	// A pause that was changed again meanwhile is written by that change.
	if pause {
		s.pauseUnsaved = false
	}
	s.mu.Unlock()
	s.saveFailed(false)
	return nil
}

// saveFailed records whether the queue is written, says so when that changes, and tries again
// until it is.
func (s *Service) saveFailed(failed bool) {
	s.mu.Lock()
	changed := s.unsaved != failed
	s.unsaved = failed
	retry := failed && !s.retrying
	s.retrying = s.retrying || retry
	s.mu.Unlock()
	if changed {
		s.bus.Publish(bus.TransfersPending, bus.TransfersPendingData{IDs: []string{}})
	}
	if retry {
		s.run.Go("transfers.keep", s.retryKeep)
	}
}

func (s *Service) retryKeep(ctx context.Context) {
	for wait := time.Second; ; wait = min(2*wait, 30*time.Second) {
		select {
		case <-ctx.Done():
			return
		case <-s.shutdown:
			return
		case <-time.After(wait):
		}
		_ = s.keep(ctx)
		s.mu.Lock()
		done := !s.unsaved
		s.retrying = !done
		s.mu.Unlock()
		if done {
			return
		}
	}
}

// keepBoard writes a board's state, unless its transfer has ended meanwhile.
func keepBoard(ctx context.Context, tx *sql.Tx, id, raw string) error {
	var open bool
	err := tx.QueryRowContext(ctx, `SELECT ended_ms IS NULL FROM transfers WHERE id = ?`, id).Scan(&open)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !open {
		return nil
	}
	if err != nil {
		return err
	}
	return db.SetMeta(ctx, tx, boardKeyPrefix+id, raw)
}

// forgetBoard drops what was kept of a transfer that ended. An interrupted one keeps it, to come
// back with at the next start, and a failed one keeps what was seen of the files that it was
// moving, which its retry needs to tell the ones that have arrived.
func forgetBoard(ctx context.Context, tx *sql.Tx, id string, final State) error {
	if final == "" || final == StateInterrupted {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM meta WHERE key = ?`, boardKeyPrefix+id); err != nil {
		return err
	}
	if final == StateFailed {
		return nil
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM meta WHERE key LIKE ?`, movingPrefix+id+".%")
	return err
}

// left is a transfer that the last run of the app didn't finish.
type left struct {
	id, request, sources              string
	operation                         operations.Operation
	destination, output, args, preset sql.NullString
	originID, originName              sql.NullString
	origin                            OriginKind
	state                             State
	resume, dryRun, started, ended    bool
	// retried is set when another row already goes on from this one.
	retried     bool
	seq, create int64
}

// requeue is a transfer to put back into the queue.
type requeue struct {
	rw    row
	seq   int64
	state operations.BoardState
	// moving has the files that were being moved, by their items.
	moving map[string]operations.Seen
	// was is the transfer it comes from, which is its own id when it keeps its row.
	was string
}

// Recover ends what a killed app left open, and puts back into the queue what is to go on. All of
// it is written in one transaction, so that a second kill during it loses nothing: every row is
// then either as it was, or queued and restored.
func (s *Service) Recover(ctx context.Context, lastLogMS int64) error {
	if lastLogMS <= 0 {
		lastLogMS = s.now().UnixMilli()
	}
	var (
		todo    []requeue
		refused []refusal
	)
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		todo, refused = nil, nil
		kept, err := takeKept(ctx, tx, boardKeyPrefix)
		if err != nil {
			return err
		}
		moving, err := takeMoving(ctx, tx)
		if err != nil {
			return err
		}
		places, legacy, err := takeOrder(ctx, tx)
		if err != nil {
			return err
		}
		all, err := leftOpen(ctx, tx, kept)
		if err != nil {
			return err
		}
		// The ones that ran come first, then the ones that waited, in the order they had.
		place := func(x left) int {
			if at, ok := places[x.id]; ok || legacy {
				return at
			}
			return len(places) + 1
		}
		slices.SortStableFunc(all, func(a, b left) int { return cmp.Compare(place(a), place(b)) })
		interrupted := 0
		for _, x := range all {
			raw, marked := kept[x.id]
			k, intact := parseKept(raw, marked)
			// Another build has ended a row that was left open.
			dealt := marked && intact && k.Open && x.ended && !x.resume
			live := !x.ended && (x.state == StateQueued || x.state == StateRunning || x.state == StateInterrupted)
			plan, planErr := operations.ParsePlan([]byte(x.request))
			free := planErr == nil && unlimited(plan)
			// A row that a shutdown interrupted comes back if it was to be resumed, or kept.
			again := x.resume && (live || x.state == StateInterrupted) ||
				resumable(x.operation, x.origin) && !free && !dealt &&
					(live && (x.state != StateInterrupted || marked) || marked && x.state == StateInterrupted && !x.retried)
			same := again && live && x.state == StateQueued && !x.started && planErr == nil
			if live && !same && x.state != StateInterrupted {
				interrupted++
				if _, err := tx.ExecContext(ctx, `UPDATE transfers SET state = 'interrupted'
					WHERE id = ?`, x.id); err != nil {
					return err
				}
			}
			if !same {
				if _, err := tx.ExecContext(ctx, `UPDATE transfers SET resume = 0,
					ended_ms = COALESCE(ended_ms, MAX(created_ms, ?)) WHERE id = ?`, lastLogMS, x.id); err != nil {
					return err
				}
			}
			// Only an intact shutdown that no other build has run since has a say.
			cont := intact && (x.resume || k.Continue && !x.ended)
			state := k.BoardState
			// What the journal says is done is newer than the board's last write.
			for item, seen := range moving[x.id] {
				i, err := strconv.Atoi(item)
				if seen.Done && err == nil && !slices.Contains(state.Done, i) {
					state.Done, state.Finished = append(state.Done, i), state.Finished+1
				}
			}
			if !same && planErr == nil && (marked || len(moving[x.id]) > 0) {
				if err := recordLeft(ctx, tx, x.id, plan, []byte(x.output.String), state); err != nil {
					return err
				}
			}
			if !again {
				continue
			}
			if planErr != nil {
				refused = append(refused, refusal{x.id, planErr})
				continue
			}
			state.Restored = state.Restored || !cont && !free
			req := requeue{was: x.id, seq: x.seq, rw: x.row(plan), moving: moving[x.id]}
			if same {
				if _, err := tx.ExecContext(ctx, `UPDATE transfers SET state = 'queued', resume = 0
					WHERE id = ?`, x.id); err != nil {
					return err
				}
			} else {
				rest, next, to := remainder(plan, []byte(x.output.String), state)
				if len(rest.Steps) == 0 {
					s.log.InfoContext(ctx, "not resuming a transfer: each of its steps had succeeded", "transfer", x.id)
					continue
				}
				if x.started {
					for i := range rest.Steps {
						rest.Steps[i].Again = true
					}
				}
				if err := rest.Check(); err != nil {
					refused = append(refused, refusal{x.id, fmt.Errorf("the transfer's plan: %w", err)})
					continue
				}
				state = next
				state.Ran = state.Ran || x.started
				if len(rest.Steps) < len(plan.Steps) {
					req.rw.sources = make([]string, len(rest.Steps))
					for i, st := range rest.Steps {
						req.rw.sources[i] = st.Source()
					}
				}
				req.moving = map[string]operations.Seen{}
				for item, seen := range moving[x.id] {
					if at, ok := to[item]; ok {
						req.moving[at] = seen
					}
				}
				req.rw.plan, req.rw.retryOf, req.rw.id = rest, x.id, newID(s.now())
				if req.seq, err = s.insertRow(ctx, tx, req.rw); err != nil {
					return err
				}
			}
			req.state = state
			if !free {
				out, err := marshalKept(state, false)
				if err != nil {
					return err
				}
				if err := db.SetMeta(ctx, tx, boardKeyPrefix+req.rw.id, out); err != nil {
					return err
				}
				for item, seen := range req.moving {
					if err := keepMoving(ctx, tx, req.rw.id, item, seen); err != nil {
						return err
					}
				}
			}
			todo = append(todo, req)
		}
		// Anything else that was left open, such as a stopped transfer that didn't get its end.
		if _, err := tx.ExecContext(ctx, `UPDATE transfers SET ended_ms = MAX(created_ms, ?)
			WHERE ended_ms IS NULL AND state NOT IN ('queued','running')`, lastLogMS); err != nil {
			return err
		}
		s.interrupted.Store(int64(interrupted))
		return nil
	})
	if err != nil {
		return fmt.Errorf("recovering the transfer ledger: %w", err)
	}
	for _, r := range refused {
		if t, ok := s.resumeRefused(ctx, r.id, r.cause); ok {
			s.toast(ctx, notifications.NotificationEventJobFailed, t)
		}
	}
	s.requeue(ctx, todo)
	_ = s.keep(ctx)
	return nil
}

type refusal struct {
	id    string
	cause error
}

// requeue builds the waiting transfers from their rows, and starts those that may.
func (s *Service) requeue(ctx context.Context, todo []requeue) {
	var waiting []*pending
	s.promote(func() []*pending {
		var admitted []*pending
		for _, r := range todo {
			id := r.rw.id
			p := &pending{
				ctx: logs.With(context.WithoutCancel(ctx), logs.Transfer(id), logs.StatsGroup(groupOf(id)),
					logs.Operation(string(r.rw.operation))),
				rw: r.rw, seq: r.seq, free: unlimited(r.rw.plan), board: operations.NewBoard(r.rw.plan),
			}
			if s.wholeFolders {
				p.board.KeepFolders()
			}
			p.board.Restore(r.state)
			if keepable(p) {
				p.board.SetJournal(s.newJournal(id, r.moving))
				p.journaled = true
			}
			p.board.SetPaused(s.paused)
			s.open[id] = p
			s.readSizes(p)
			if p.free || s.queue.enter(id, p, false) {
				admitted = append(admitted, p)
			} else {
				p.waited = true
				waiting = append(waiting, p)
			}
			s.log.InfoContext(ctx, "transfer resumed", "transfer", r.was, "as", id, "restored", r.state.Restored)
		}
		return admitted
	})
	for _, p := range waiting {
		s.changed(p.rw.id, StateQueued, p.rw.operation, p.rw.sources, p.rw.destination)
	}
}

// recordLeft writes what was done, and what was removed from the queue, into the outcome of a
// transfer that another goes on from, where a retry and History read it. A killed app wrote no
// outcome, and the row that goes on leaves both out of its plan.
func recordLeft(ctx context.Context, tx *sql.Tx, id string, p operations.Plan, output []byte, state operations.BoardState) error {
	if len(state.Skipped)+len(state.Done) == 0 {
		return nil
	}
	out, ok := parseOutcome(output)
	if !ok || len(out.Errors) != len(p.Steps) {
		out = outcome{V: outcomeVersion, Errors: make([]string, len(p.Steps))}
		for i := range out.Errors {
			if !slices.Contains(state.Done, i) {
				out.Errors[i] = i18n.Save(context.Canceled)
			}
		}
	}
	for _, i := range state.Done {
		if i >= 0 && i < len(out.Errors) {
			out.Errors[i] = ""
		}
	}
	files := map[int][]string{}
	for _, item := range state.Skipped {
		step, remote, isFile := strings.Cut(item, "/")
		i, err := strconv.Atoi(step)
		switch {
		case err != nil || i < 0 || i >= len(p.Steps):
		case isFile:
			if !slices.Contains(out.Except[i], remote) && !slices.Contains(p.Steps[i].Except, remote) {
				files[i] = append(files[i], remote)
				out.Removed++
			}
		case !slices.Contains(out.Skipped, i):
			out.Skipped, out.Errors[i] = append(out.Skipped, i), ""
		}
	}
	for i, f := range files {
		out.except(i, append(out.Except[i], f...))
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE transfers SET job_output = ? WHERE id = ?`, string(raw), id)
	return err
}

// parseKept reads what was kept of a transfer. A row without a key has nothing to say against its
// resume column. What can't be read is not intact, and comes back restored, without order and
// holds.
func parseKept(raw string, ok bool) (keptBoard, bool) {
	k := keptBoard{BoardState: operations.BoardState{V: 1}}
	if !ok {
		return k, true
	}
	var read keptBoard
	if json.Unmarshal([]byte(raw), &read) != nil || read.V != 1 {
		k.Restored = true
		return k, false
	}
	return read, true
}

// remainder is what of a plan was left to do, by its outcome and its board, and the board's state
// for the plan of those steps, and where each kept step has gone to. A file that was in progress
// is left to do, from the start.
func remainder(p operations.Plan, output []byte, state operations.BoardState) (operations.Plan, operations.BoardState, map[string]string) {
	out, ok := parseOutcome(output)
	ok = ok && len(out.Errors) == len(p.Steps)
	done := map[int]bool{}
	for _, i := range state.Done {
		done[i] = true
	}
	removed := map[int][]string{}
	for _, id := range state.Skipped {
		step, remote, isFile := strings.Cut(id, "/")
		i, err := strconv.Atoi(step)
		switch {
		case err != nil:
		case isFile:
			removed[i] = append(removed[i], remote)
		default:
			done[i] = true
		}
	}
	rest := p
	rest.Steps = nil
	to := map[string]string{}
	for i, st := range p.Steps {
		if done[i] || ok && out.Errors[i] == "" {
			continue
		}
		if ok {
			st = out.leaveOut(i, st)
		}
		if files := removed[i]; len(files) > 0 {
			st.Except = slices.Compact(slices.Sorted(slices.Values(slices.Concat(st.Except, files))))
		}
		to[strconv.Itoa(i)] = strconv.Itoa(len(rest.Steps))
		rest.Steps = append(rest.Steps, st)
	}
	remap := func(ids []string) []string {
		moved := []string{}
		for _, id := range ids {
			step, remote, isFile := strings.Cut(id, "/")
			if at, kept := to[step]; kept {
				if isFile {
					at += "/" + remote
				}
				moved = append(moved, at)
			}
		}
		return moved
	}
	next := state
	next.Done = []int{}
	next.Held, next.Skipped, next.Order = remap(state.Held), remap(state.Skipped), remap(state.Order)
	return rest, next, to
}

func (x left) row(plan operations.Plan) row {
	rw := row{
		id: x.id, operation: x.operation, destination: x.destination.String, dryRun: x.dryRun, plan: plan,
		origin: Origin{Kind: x.origin, ID: x.originID.String, Name: x.originName.String},
	}
	_ = json.Unmarshal([]byte(x.sources), &rw.sources)
	if rw.sources == nil {
		rw.sources = []string{}
	}
	if x.args.Valid {
		rw.args = json.RawMessage(x.args.String)
	}
	if x.preset.Valid {
		rw.preset = json.RawMessage(x.preset.String)
	}
	return rw
}

// takeKept reads and forgets the meta rows that start with prefix, by what follows it.
func takeKept(ctx context.Context, tx *sql.Tx, prefix string) (map[string]string, error) {
	return readPrefix(ctx, tx, `DELETE FROM meta WHERE key LIKE ? RETURNING key, value`, prefix)
}

// readPrefix runs query, which picks the keys and values of the meta rows that start with prefix.
func readPrefix(ctx context.Context, tx *sql.Tx, query, prefix string) (map[string]string, error) {
	rows, err := tx.QueryContext(ctx, query, prefix+"%")
	if err != nil {
		return nil, err
	}
	type kv struct{ key, value string }
	all, err := db.Collect(rows, func(r db.Scanner) (kv, error) {
		var x kv
		err := r.Scan(&x.key, &x.value)
		return x, err
	})
	out := map[string]string{}
	for _, x := range all {
		out[strings.TrimPrefix(x.key, prefix)] = x.value
	}
	return out, err
}

// failedMoves picks the keys of movingPrefix that belong to a transfer that has failed.
const failedMoves = `EXISTS (SELECT 1 FROM transfers t WHERE t.state = 'failed' AND t.ended_ms IS NOT NULL
	AND meta.key LIKE ? || t.id || '.%')`

// takeMoving reads the files that were being moved, by transfer and item, and forgets them,
// except those of failed transfers.
func takeMoving(ctx context.Context, tx *sql.Tx) (map[string]map[string]operations.Seen, error) {
	all, err := readPrefix(ctx, tx, `SELECT key, value FROM meta WHERE key LIKE ?`, movingPrefix)
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM meta WHERE key LIKE ? AND NOT `+failedMoves,
		movingPrefix+"%", movingPrefix); err != nil {
		return nil, err
	}
	return byTransfer(all), nil
}

// movesOf reads what was seen of the files that one transfer was moving, by item.
func (s *Service) movesOf(ctx context.Context, id string) (map[string]operations.Seen, error) {
	var out map[string]operations.Seen
	err := s.db.Read(ctx, func(tx *sql.Tx) error {
		all, err := readPrefix(ctx, tx, `SELECT key, value FROM meta WHERE key LIKE ?`, movingPrefix+id+".")
		items := map[string]string{}
		for item, raw := range all {
			items[id+"."+item] = raw
		}
		out = byTransfer(items)[id]
		return err
	})
	return out, err
}

func byTransfer(all map[string]string) map[string]map[string]operations.Seen {
	out := map[string]map[string]operations.Seen{}
	for key, raw := range all {
		id, item, ok := strings.Cut(key, ".")
		var seen operations.Seen
		// What can't be read proves nothing.
		if !ok || json.Unmarshal([]byte(raw), &seen) != nil {
			continue
		}
		if out[id] == nil {
			out[id] = map[string]operations.Seen{}
		}
		out[id][item] = seen
	}
	return out
}

// takeOrder reads and forgets the places of the open transfers, from 1. legacy is set for the
// order that older builds saved at a shutdown, of the waiting ones only.
func takeOrder(ctx context.Context, tx *sql.Tx) (places map[string]int, legacy bool, err error) {
	places = map[string]int{}
	for _, key := range []string{resumeOrderKey, queueOrderKey} {
		var raw string
		err := tx.QueryRowContext(ctx, `DELETE FROM meta WHERE key = ? RETURNING value`, key).Scan(&raw)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, false, err
		}
		var ids []string
		// An unreadable order only loses the order.
		if json.Unmarshal([]byte(raw), &ids) != nil {
			continue
		}
		legacy = key == resumeOrderKey
		places = make(map[string]int, len(ids))
		for i, id := range ids {
			places[id] = i + 1
		}
	}
	return places, legacy, nil
}

// leftOpen lists the rows that are open, that are to be resumed, or that something was kept of.
func leftOpen(ctx context.Context, tx *sql.Tx, kept map[string]string) ([]left, error) {
	ids, err := json.Marshal(slices.Collect(func(yield func(string) bool) {
		for id := range kept {
			if !yield(id) {
				return
			}
		}
	}))
	if err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT id, seq, created_ms, operation, request, sources,
		destination, job_output, args, preset, origin_kind, origin_id, origin_name, state, resume,
		is_dry_run, started_ms IS NOT NULL, ended_ms IS NOT NULL,
		EXISTS (SELECT 1 FROM transfers r WHERE r.retry_of = t.id)
		FROM transfers t WHERE ended_ms IS NULL OR resume = 1 OR id IN (SELECT value FROM json_each(?))
		ORDER BY created_ms, id`, string(ids))
	if err != nil {
		return nil, err
	}
	return db.Collect(rows, func(r db.Scanner) (left, error) {
		var x left
		err := r.Scan(&x.id, &x.seq, &x.create, &x.operation, &x.request, &x.sources, &x.destination,
			&x.output, &x.args, &x.preset, &x.origin, &x.originID, &x.originName, &x.state, &x.resume,
			&x.dryRun, &x.started, &x.ended, &x.retried)
		return x, err
	})
}

// KeptWork is what a quit keeps of one open transfer.
type KeptWork struct {
	// Started is set for a transfer that runs, which the quit stops.
	Started bool
	// Items counts what waits or is paused.
	Items int
}

// Kept returns what would be kept of the open transfers, by id, if the app quit now.
func (s *Service) Kept() map[string]KeptWork {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]KeptWork{}
	for id, p := range s.open {
		if keepable(p) {
			c := p.board.Counts()
			out[id] = KeptWork{Started: s.running[id] != nil, Items: c.Waiting + c.Held + c.Listing}
		}
	}
	return out
}
