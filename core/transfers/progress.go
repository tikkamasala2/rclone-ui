package transfers

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/rclone/rclone/fs/accounting"

	"github.com/rclone/rclone-ui/core/bus"
	"github.com/rclone/rclone-ui/core/operations"
	"github.com/rclone/rclone-ui/core/rclone"
)

const (
	tickEvery       = time.Second
	liveTransferred = 50
)

func (s *Service) startTicker() {
	if s.ticking {
		return
	}
	s.ticking = true
	s.run.Go("transfers.progress", s.tickLoop)
}

func (s *Service) tickLoop(ctx context.Context) {
	t := time.NewTicker(tickEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			s.mu.Lock()
			s.ticking = false
			s.mu.Unlock()
			return
		case <-t.C:
		}
		if !s.tick(ctx) {
			return
		}
	}
}

func (s *Service) tick(ctx context.Context) bool {
	// A transfer can become idle without anyone asking for it, when only held items are left.
	s.promote(s.reconcile)
	if s.ticks++; s.ticks%keepEvery == 0 {
		_ = s.keep(ctx)
	}
	s.mu.Lock()
	for id := range s.running {
		s.readSizes(s.open[id])
	}
	if len(s.running) == 0 {
		s.ticking = false
		s.mu.Unlock()
		return false
	}
	all := make([]*running, 0, len(s.running))
	for _, rn := range s.running {
		all = append(all, rn)
	}
	paused := s.paused
	s.mu.Unlock()

	type merge struct {
		id   string
		rows []fileRow
	}
	var merges []merge
	var pendingIDs []string
	items := make(map[string]bus.TransferProgress, len(all))
	for _, rn := range all {
		done := rn.finished()
		capCompleted(rn.stats)
		stepOf := stepMatcher(rn.plan, rn.rec.Steps())
		p := progressOf(rn.seq, rn.stats, done)
		rn.steadySpeed(&p)
		ofBoard(&p, rn.plan, rn.board, paused, rn.stats)
		rn.finishing = markFinishing(&p, rn.finishing, s.now().UnixMilli())
		c, w := rn.board.Counts(), rn.waitingMark()
		if c != rn.counted || w != rn.listedWaiting {
			rn.counted, rn.listedWaiting = c, w
			pendingIDs = append(pendingIDs, rn.id)
		}
		items[rn.id] = p
		if rn.watcher {
			p := items[rn.id]
			p.Watcher = true
			items[rn.id] = p
		}
		// rclone lists up to maxCompleted finished files again on each tick.
		seen := make(map[fileKey]int64, len(done))
		var rows []fileRow
		for _, snap := range done {
			k := keyOf(snap)
			at := snap.CompletedAt.UnixNano()
			seen[k] = at
			if rn.prev[k] != at {
				rows = append(rows, rowOf(snap, stepOf))
			}
		}
		rn.prev = seen
		if len(rows) > 0 {
			merges = append(merges, merge{rn.id, rows})
		}
	}
	if s.snapshotted != nil {
		s.snapshotted()
	}
	if len(merges) > 0 {
		err := s.db.Write(ctx, func(tx *sql.Tx) error {
			m, err := newFileMerger(ctx, tx)
			if err != nil {
				return err
			}
			defer m.close()
			for _, mg := range merges {
				var open bool
				err := tx.QueryRowContext(ctx, `SELECT ended_ms IS NULL FROM transfers WHERE id = ?`, mg.id).Scan(&open)
				if errors.Is(err, sql.ErrNoRows) || err == nil && !open {
					continue
				}
				if err != nil {
					return err
				}
				for _, r := range mg.rows {
					if err := m.add(ctx, mg.id, r); err != nil {
						return err
					}
				}
			}
			return m.trim(ctx)
		})
		if err != nil && ctx.Err() == nil {
			s.log.ErrorContext(ctx, "recording transfers' files", "error", err)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	live := make(map[string]bus.TransferProgress, len(all))
	for _, rn := range all {
		if s.running[rn.id] != rn {
			continue
		}
		p := items[rn.id]
		rn.live = &p
		live[rn.id] = p
	}
	s.bus.Publish(bus.TransfersProgress, bus.TransfersProgressData{Items: live})
	s.saidPending(pendingIDs)
	return true
}

func progressOf(seq int64, stats counters, done []accounting.TransferSnapshot) bus.TransferProgress {
	st := rclone.StatsOf(stats, false)
	p := bus.TransferProgress{
		Seq: seq, State: string(StateRunning),
		Bytes: stats.GetBytes(), TotalBytes: st.TotalBytes, Speed: st.Speed,
		Files: stats.GetTransfers(), TotalFiles: st.TotalTransfers,
		Errors: stats.GetErrors(), Checks: stats.GetChecks(), Listed: st.Listed, Deletes: deletesOf(stats),
		Transferring: []bus.TransferringFile{}, Checking: []bus.CheckingFile{},
		Transferred: []bus.TransferredFile{},
	}
	if st.ETASeconds != nil {
		e := int64(math.Round(*st.ETASeconds))
		p.ETASeconds = &e
	}
	if p.TotalBytes > 0 {
		p.Pct = int(min(100, p.Bytes*100/p.TotalBytes))
	}
	for _, tr := range st.Transferring {
		p.Transferring = append(p.Transferring, bus.TransferringFile{
			Name: tr.Name, Size: tr.Size, Bytes: tr.Bytes, Pct: tr.Percentage, Speed: tr.Speed,
		})
	}
	for _, name := range st.Checking {
		p.Checking = append(p.Checking, bus.CheckingFile{Name: name})
	}
	var files []accounting.TransferSnapshot
	for _, snap := range done {
		if !snap.Checked {
			files = append(files, snap)
		}
	}
	slices.SortStableFunc(files, func(a, b accounting.TransferSnapshot) int {
		return b.CompletedAt.Compare(a.CompletedAt)
	})
	// A moved file is there twice, once for the move and once for the copy that it is made of.
	seen := map[fileKey]bool{}
	files = slices.DeleteFunc(files, func(snap accounting.TransferSnapshot) bool {
		k := fileKey{snap.SrcFs, snap.Name, ""}
		again := seen[k]
		seen[k] = true
		return again
	})
	for _, snap := range files[:min(len(files), liveTransferred)] {
		f := bus.TransferredFile{Name: snap.Name, Size: snap.Size, Bytes: snap.Bytes}
		if snap.Error != nil {
			f.Error = snap.Error.Error()
		}
		p.Transferred = append(p.Transferred, f)
	}
	return p
}

// ofBoard adds what the board knows to a transfer's progress. A plan of several steps takes its
// totals from the board and from the stats of each folder (leftOf). Its files are then its items.
func ofBoard(p *bus.TransferProgress, plan operations.Plan, board *operations.Board, paused bool,
	stats counters) {
	c, running := board.CountsAndRunning()
	p.Waiting, p.Held, p.Skipped, p.Listing = c.Waiting, c.Held, c.Skipped, c.Listing
	// A folder that still lists, or waits to be listed, has more to come.
	if c.Growing {
		p.Listing = max(p.Listing, 1)
	}
	p.Paused = board.Idle() || paused && board.Pauses() && !plan.Whole() && !board.RunningFolder()
	p.SizesKnown = true
	if ofItems(plan, board) {
		whole, folders := board.WholeFolders()
		left, known, found := leftOf(stats, running, whole, p.Transferring)
		p.SizesKnown = c.SizesKnown && !c.Growing && known
		p.ItemsDone, p.Items = c.Done, c.Done+c.Failed+c.Running+c.Waiting+c.Held+c.Listing
		if folders > 0 {
			p.Files = filesOf(plan, stats)
			if _, ok := stats.(tally); ok && p.SizesKnown && found && c.Waiting+c.Held == 0 {
				// With nothing left to list or to start, rclone's own number is complete. It is read
				// again, because rclone may have found the last since p was made.
				p.TotalFiles = max(rclone.StatsOf(stats, true).TotalTransfers, p.Files)
			} else {
				p.TotalFiles = 0
			}
		} else {
			done, all := board.FileCount()
			p.Files, p.TotalFiles = int64(done), int64(all)
		}
		total := p.Bytes + c.WaitingBytes + c.HeldBytes + left
		p.TotalBytes, p.Pct, p.ETASeconds = total, 0, nil
		if p.SizesKnown && total > 0 {
			p.Pct = int(min(100, p.Bytes*100/total))
			// What is held takes no time until it is resumed.
			if p.Speed > 0 {
				eta := int64(math.Round(float64(total-c.HeldBytes-p.Bytes) / p.Speed))
				p.ETASeconds = &eta
			}
		}
		// Items without a size would add nothing to the total.
		if c.Waiting+c.Held > 0 {
			p.Pct = min(p.Pct, 99)
		}
	}
	// rclone leaves a file without a size out of its total until it is done, so alone it is at 100 %.
	if p.Bytes >= p.TotalBytes && slices.ContainsFunc(p.Transferring, func(f bus.TransferringFile) bool { return f.Size < 0 }) {
		p.SizesKnown = false
	}
	if !p.SizesKnown {
		// What rclone has found so far is no total: its share would say that all is nearly done.
		p.TotalBytes, p.Pct, p.ETASeconds = 0, 0, nil
	}
	if p.Paused {
		p.ETASeconds = nil
	}
}

// filesOf counts the files that rclone has transferred. Folders that share a group (see
// operations.StepStats) are counted by name, so of two that have a file of the same name in progress
// it misses one. Each file that it moves also counts as a rename, whatever its name.
func filesOf(plan operations.Plan, stats counters) int64 {
	n := stats.GetTransfers()
	if !slices.ContainsFunc(plan.Steps, func(s operations.Step) bool { return s.Op != operations.OpMove && s.Op != operations.OpMoveFile }) {
		n = max(n, stats.Renames(0))
	}
	return n
}

// ofItems reports whether a transfer's totals come from its board.
func ofItems(plan operations.Plan, board *operations.Board) bool {
	return !plan.Whole() && (len(plan.Steps) > 1 || board.Split() || board.FinishedBefore() > 0)
}

// notStarted is the size of the running files that rclone hasn't started to count, which would
// otherwise be missing from the total until it does.
func notStarted(running []operations.Item, transferring []bus.TransferringFile, stats counters) int64 {
	if !slices.ContainsFunc(running, func(it operations.Item) bool { return !it.Folder && it.Size > 0 }) {
		return 0
	}
	var names []string
	for _, t := range transferring {
		names = append(names, t.Name)
	}
	for _, snap := range stats.Transferred() {
		if !snap.Checked {
			names = append(names, snap.Name)
		}
	}
	var total int64
	for _, it := range running {
		at := slices.IndexFunc(names, func(name string) bool {
			return it.Source == name || strings.HasSuffix(it.Source, "/"+name) || strings.HasSuffix(it.Source, ":"+name)
		})
		if at >= 0 {
			// A name stands for one item only.
			names = slices.Delete(names, at, at+1)
		} else if !it.Folder {
			total += max(it.Size, 0)
		}
	}
	return total
}

// capCompleted sets the most finished files that stats keeps back to maxCompleted, and lets go of
// the oldest ones past it. A bisync lifts the cap (see maxCompleted), and without it each tick
// would copy and sort every file that the bisync finished, and its end would write them all.
func capCompleted(stats counters) {
	stats.SetMaxCompletedTransfers(maxCompleted)
	stats.RemoveDoneTransfers()
}
