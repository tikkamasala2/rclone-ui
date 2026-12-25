package transfers

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/rclone/rclone-ui/core/bus"
	"github.com/rclone/rclone-ui/core/errs"
	"github.com/rclone/rclone-ui/core/i18n"
	"github.com/rclone/rclone-ui/core/operations"
)

const maxRefs = 10_000

// ItemRef names an item of a transfer. An Item of "" is the whole transfer.
type ItemRef struct {
	Transfer string `json:"transfer"`
	Item     string `json:"item"`
}

// Changed counts the refs that an action changed, and the ones that were too late: started,
// ended, or in an order that can't change.
type Changed struct {
	Changed int `json:"changed"`
	Gone    int `json:"gone"`
	// Unsaved is set when the change was made and couldn't be written, so that a restart could
	// lose it. It is written again until it holds.
	Unsaved bool `json:"unsaved,omitempty"`
}

// QueueState counts the items of every open transfer.
type QueueState struct {
	Paused       bool  `json:"paused"`
	Running      int   `json:"running"`
	Waiting      int   `json:"waiting"`
	Held         int   `json:"held"`
	WaitingBytes int64 `json:"waitingBytes"`
	SizesKnown   bool  `json:"sizesKnown"`
	// Growing is set while a folder is still to be listed, so that there are more items than
	// these counts say.
	Growing bool `json:"growing"`
	// Transfers counts the open transfers.
	Transfers int `json:"transfers"`
	// Stalled is set when everything that is pending is paused, so that nothing goes on.
	Stalled bool `json:"stalled"`
	// HeldByUser counts the items that the user has paused by hand, which only resuming them,
	// or "Resume all", lets go.
	HeldByUser int `json:"heldByUser"`
	// Unsaved is set while a change of the queue isn't written.
	Unsaved bool `json:"unsaved"`
	// Unpausable lists the running syncs, bisyncs and whole folders, which the pause can't stop.
	Unpausable []Unpausable `json:"unpausable"`
}

type Unpausable struct {
	ID  string `json:"id"`
	Seq int64  `json:"seq"`
	// Folder is set for a folder that rclone copies or moves as one, and not for a sync.
	Folder bool `json:"folder"`
}

// PendingQuery picks a page of pending items. Transfer and Search narrow them, and "" keeps all.
type PendingQuery struct {
	Transfer string `json:"transfer"`
	Search   string `json:"search"`
	Offset   int    `json:"offset"`
	Limit    int    `json:"limit"` // at most 200
}

type PendingPage struct {
	Items []PendingItem `json:"items"`
	Total int           `json:"total"`
	// Groups describes each transfer that has items, whatever the page.
	Groups []PendingGroup `json:"groups"`
}

type PendingItem struct {
	ItemRef
	Seq         int64                `json:"seq"`
	Action      Action               `json:"action"`
	Name        string               `json:"name"`
	Source      string               `json:"source"`
	Destination string               `json:"destination"`
	Folder      bool                 `json:"folder"`
	Size        int64                `json:"size"` // -1 when unknown
	State       operations.ItemState `json:"state"`
	Movable     bool                 `json:"movable"`
}

type PendingGroup struct {
	Transfer    string               `json:"transfer"`
	Seq         int64                `json:"seq"`
	Operation   operations.Operation `json:"operation"`
	Action      Action               `json:"action"`
	Destination string               `json:"destination"`
	Waiting     int                  `json:"waiting"`
	Held        int                  `json:"held"`
	Running     int                  `json:"running"`
	// FilesWaiting counts the files that a sync or a bisync still has to copy. Its rows, when
	// it has any, can't be changed.
	FilesWaiting int `json:"filesWaiting"`
	Done         int `json:"done"` // the failed ones too
	Total        int `json:"total"`
	// Growing is set while Total is still to grow.
	Growing bool `json:"growing"`
	// QueuePosition is as in Transfer: 0 for a transfer that doesn't wait.
	QueuePosition int  `json:"queuePosition"`
	WholeHeld     bool `json:"wholeHeld"`
	// Pausable is set while a pause of the whole transfer would keep something from starting.
	Pausable bool `json:"pausable"`
	// RunningFolder is set while a folder runs that no pause can stop.
	RunningFolder bool `json:"runningFolder"`
	Restored      bool `json:"restored"`
	// OwnHeld counts the items that the user has paused, which resuming what came back leaves
	// paused.
	OwnHeld int `json:"ownHeld"`
}

// ResumeRestored is the Resume of the "from last time" banner: what came back stops waiting, and
// everything that the user paused stays paused.
func (s *Service) ResumeRestored() error {
	_, err := s.act(s.openRefs(), func(p *pending, _ []string, n *Changed) []*pending {
		if p.board.LiftRestored() {
			n.Changed++
		}
		return nil
	})
	return err
}

func (s *Service) openRefs() []ItemRef {
	s.mu.Lock()
	defer s.mu.Unlock()
	refs := make([]ItemRef, 0, len(s.open))
	for id := range s.open {
		refs = append(refs, ItemRef{Transfer: id})
	}
	return refs
}

// ResumeAll is "Resume all": it lifts the pause of the queue and every pause that the user made of
// a transfer or an item. Only an action that says so calls it.
func (s *Service) ResumeAll() error {
	var failed error
	if s.Queue().Paused {
		failed = s.SetPaused(false)
	}
	refs := s.openRefs()
	// The first round ends the wait of a restored transfer, which leaves the pauses of single
	// items, and the second ends those.
	for range 2 {
		if _, err := s.Hold(refs, false); err != nil {
			return err
		}
	}
	return failed
}

var pendingStates = []operations.ItemState{
	operations.ItemRunning, operations.ItemWaiting, operations.ItemHeld, operations.ItemListing,
}

// SetPaused pauses or resumes the queue, and keeps that over a restart.
func (s *Service) SetPaused(on bool) error {
	var ids []string
	done := false
	s.promote(func() []*pending {
		done = true
		s.paused, s.pauseUnsaved = on, true
		for id, p := range s.open {
			p.board.SetPaused(on)
			ids = append(ids, id)
		}
		return s.reconcile()
	})
	if !done {
		return ErrShuttingDown
	}
	err := s.keep(context.Background())
	// Publish even with nothing open, so that every window reads the pause.
	s.bus.Publish(bus.TransfersPending, bus.TransfersPendingData{IDs: append([]string{}, ids...)})
	if err != nil {
		// i18n: The value is the reason.
		return errs.Sentence(i18n.M("This couldn't be saved, and could be lost if Rclone UI closes. It is tried again: %v", err))
	}
	return nil
}

func (s *Service) saidPending(ids []string) {
	if len(ids) > 0 {
		s.bus.Publish(bus.TransfersPending, bus.TransfersPendingData{IDs: ids})
	}
}

// reconcile takes back the slot of each transfer that has become idle, and takes one, beyond the
// limit if need be, for each that is idle no more. It returns the waiting transfers that may then
// start. The caller holds mu, and starts them (promote).
func (s *Service) reconcile() []*pending {
	for _, rn := range s.running {
		if rn.left || rn.free {
			continue
		}
		if idle := rn.board.Idle(); idle != rn.parked {
			rn.parked = idle
			if idle {
				s.queue.busy--
			} else {
				s.queue.busy++
			}
		}
	}
	return s.queue.admit()
}

// openOrder lists the open transfers: the ones that don't wait, by their start, then the waiting
// ones, by their place. The caller holds mu.
func (s *Service) openOrder() (ids []string, places map[string]int) {
	places = s.queue.positions()
	startOf := func(id string) int64 {
		if rn := s.running[id]; rn != nil {
			return rn.startedMS
		}
		return 0
	}
	ids = slices.SortedFunc(maps.Keys(s.open), func(a, b string) int {
		return cmp.Or(cmp.Compare(places[a], places[b]), cmp.Compare(startOf(a), startOf(b)),
			cmp.Compare(s.open[a].seq, s.open[b].seq))
	})
	return ids, places
}

func (s *Service) Queue() QueueState {
	s.mu.Lock()
	defer s.mu.Unlock()
	q := QueueState{Paused: s.paused, Unsaved: s.unsaved, SizesKnown: true, Transfers: len(s.open), Unpausable: []Unpausable{}}
	ids, _ := s.openOrder()
	listing := false
	for _, id := range ids {
		p := s.open[id]
		c := p.board.Counts()
		q.Running += c.Running
		q.Waiting += c.Waiting
		q.Held += c.Held
		if !p.free {
			q.HeldByUser += p.board.OwnHeld()
		}
		q.WaitingBytes += c.WaitingBytes
		q.SizesKnown = q.SizesKnown && c.SizesKnown
		q.Growing = q.Growing || c.Growing
		listing = listing || c.Listing > 0
		if s.running[id] == nil {
			continue
		}
		// A delete runs whatever the pause says, and a transfer started by hand runs despite it.
		folder := p.board.Pauses() && p.board.RunningFolder()
		if folder || p.rw.plan.Whole() && !p.board.Idle() {
			q.Unpausable = append(q.Unpausable, Unpausable{ID: id, Seq: p.seq, Folder: !p.rw.plan.Whole()})
		}
	}
	q.Stalled = q.Held > 0 && q.Waiting == 0 && q.Running == 0 && !listing
	return q
}

func actionOf(operation operations.Operation, plan operations.Plan) Action {
	if slices.ContainsFunc(plan.Steps, func(st operations.Step) bool { return st.Rename }) {
		return ActionRenamed
	}
	return operationActions[operation]
}

// Pending returns a page of the items that run, wait or are held, transfer by transfer, each
// transfer's running ones first.
func (s *Service) Pending(q PendingQuery) PendingPage {
	limit := q.Limit
	if limit <= 0 || limit > maxPage {
		limit = maxPage
	}
	offset := max(q.Offset, 0)
	filter := operations.Filter{States: pendingStates, Search: strings.TrimSpace(q.Search)}
	page := PendingPage{Items: []PendingItem{}, Groups: []PendingGroup{}}
	s.mu.Lock()
	defer s.mu.Unlock()
	ids, places := s.openOrder()
	for _, id := range ids {
		if q.Transfer != "" && id != q.Transfer {
			continue
		}
		p := s.open[id]
		from, want := max(offset-page.Total, 0), limit-len(page.Items)
		if want == 0 {
			// Only the total is left to count.
			from, want = 0, 1
		}
		items, total := p.board.List(filter, from, want)
		var files []operations.NotedFile
		waiting := 0
		if rn := s.running[id]; rn != nil {
			files, waiting = rn.waiting()
		}
		files = matching(files, filter.Search)
		if total+len(files) == 0 {
			continue
		}
		action := actionOf(p.rw.operation, p.rw.plan)
		for _, it := range items[:min(len(items), limit-len(page.Items))] {
			page.Items = append(page.Items, PendingItem{
				ItemRef: ItemRef{Transfer: id, Item: it.ID}, Seq: p.seq, Action: action, Name: it.Name,
				Source: it.Source, Destination: it.Destination, Folder: it.Folder, Size: it.Size,
				State: it.State, Movable: it.Movable,
			})
		}
		page.Total += total
		// The sync's files follow its one item.
		for _, file := range files[min(max(offset-page.Total, 0), len(files)):] {
			if len(page.Items) == limit {
				break
			}
			page.Items = append(page.Items, waitingItem(p, action, file))
		}
		page.Total += len(files)
		c, state := p.board.Counts(), p.board.State()
		done := c.Done + c.Failed
		page.Groups = append(page.Groups, PendingGroup{
			Transfer: id, Seq: p.seq, Operation: p.rw.operation, Action: action,
			Destination: p.rw.destination, Waiting: c.Waiting, Held: c.Held, Running: c.Running,
			FilesWaiting: waiting, Done: done, Total: done + c.Waiting + c.Held + c.Running + c.Listing, Growing: c.Growing,
			QueuePosition: places[id], WholeHeld: (state.Whole || state.Restored) && c.Waiting == 0, Restored: state.Restored,
			// A waiting transfer can be held whole, also one whose order can't change.
			Pausable:      !p.free && (p.board.Holdable() || s.queue.has(id) && c.Waiting > 0),
			RunningFolder: !p.free && p.board.Pauses() && p.board.RunningFolder(),
			OwnHeld:       p.board.OwnHeld(),
		})
	}
	return page
}

// PendingRef says of an item what a selection needs to act on it.
type PendingRef struct {
	ItemRef
	State   operations.ItemState `json:"state"`
	Movable bool                 `json:"movable"`
}

type PendingRefs struct {
	Refs  []PendingRef `json:"refs"`
	Total int          `json:"total"`
}

// PendingRefs lists every item that q picks, in Pending's order and whatever its page, up to as
// many as one action takes.
func (s *Service) PendingRefs(q PendingQuery) PendingRefs {
	filter := operations.Filter{States: pendingStates, Search: strings.TrimSpace(q.Search)}
	out := PendingRefs{Refs: []PendingRef{}}
	s.mu.Lock()
	defer s.mu.Unlock()
	ids, _ := s.openOrder()
	for _, id := range ids {
		if q.Transfer != "" && id != q.Transfer {
			continue
		}
		room := maxRefs - len(out.Refs)
		items, total := s.open[id].board.List(filter, 0, max(room, 1))
		for _, it := range items[:min(len(items), room)] {
			out.Refs = append(out.Refs, PendingRef{ItemRef{Transfer: id, Item: it.ID}, it.State, it.Movable})
		}
		out.Total += total
	}
	return out
}

// refsOf groups refs by transfer, in the order given, without repeats.
func refsOf(refs []ItemRef) (order []string, items map[string][]string, err error) {
	if len(refs) > maxRefs {
		return nil, nil, fmt.Errorf("%d items at once, and at most %d are taken", len(refs), maxRefs)
	}
	seen := map[ItemRef]bool{}
	items = map[string][]string{}
	for _, r := range refs {
		if seen[r] {
			continue
		}
		seen[r] = true
		if _, ok := items[r.Transfer]; !ok {
			order = append(order, r.Transfer)
		}
		items[r.Transfer] = append(items[r.Transfer], r.Item)
	}
	return order, items, nil
}

// act calls change for each open transfer that refs names, under mu, and starts what it returns
// and what may then start. It reports the refs of transfers that aren't open as gone.
func (s *Service) act(refs []ItemRef, change func(p *pending, ids []string, n *Changed) []*pending) (Changed, error) {
	order, items, err := refsOf(refs)
	if err != nil {
		return Changed{}, err
	}
	var (
		n       Changed
		touched []string
		done    bool
	)
	s.promote(func() []*pending {
		done = true
		var admitted []*pending
		for _, id := range order {
			p := s.open[id]
			if p == nil {
				n.Gone += len(items[id])
				continue
			}
			before := n.Changed
			admitted = append(admitted, change(p, items[id], &n)...)
			if n.Changed > before {
				touched = append(touched, id)
			}
		}
		return append(admitted, s.reconcile()...)
	})
	if !done {
		return Changed{}, ErrShuttingDown
	}
	n.Unsaved = s.keep(context.Background()) != nil
	s.saidPending(touched)
	return n, nil
}

func (n *Changed) add(changed, gone []string) {
	n.Changed += len(changed)
	n.Gone += len(gone)
}

// Hold keeps items from starting, or lets them go again. A delete, a rename or a cleanup can't
// be held: run later, it would act on what is there by then.
func (s *Service) Hold(refs []ItemRef, on bool) (Changed, error) {
	return s.act(refs, func(p *pending, ids []string, n *Changed) []*pending {
		if on && p.free {
			n.Gone += len(ids)
			return nil
		}
		if s.queue.has(p.rw.id) {
			if at := slices.Index(ids, ""); at >= 0 && p.board.HoldWaiting(on) {
				ids = slices.Delete(slices.Clone(ids), at, at+1)
				n.Changed++
			}
		}
		n.add(p.board.Hold(ids, on))
		return nil
	})
}

// Skip takes items out of the queue for good. A ref to a whole transfer stops it. A waiting
// transfer with nothing left ends at once.
func (s *Service) Skip(ctx context.Context, refs []ItemRef) (Changed, error) {
	if len(refs) > maxRefs {
		return Changed{}, fmt.Errorf("%d items at once, and at most %d are taken", len(refs), maxRefs)
	}
	var n Changed
	stopped := map[string]bool{}
	for _, r := range refs {
		if r.Item != "" || stopped[r.Transfer] {
			continue
		}
		switch err := s.Stop(ctx, r.Transfer); {
		case err == nil:
			n.Changed++
			stopped[r.Transfer] = true
		case errors.Is(err, ErrNotRunning):
			n.Gone++
		default:
			return n, err
		}
	}
	var rest []ItemRef
	for _, r := range refs {
		switch {
		case r.Item == "":
		case stopped[r.Transfer]:
			n.Gone++
		default:
			rest = append(rest, r)
		}
	}
	items, err := s.act(rest, func(p *pending, ids []string, n *Changed) []*pending {
		n.add(p.board.Skip(ids))
		if c := p.board.Counts(); c.Waiting+c.Held+c.Listing == 0 {
			if w, ok := s.queue.remove(p.rw.id); ok {
				s.ends.Add(1)
				go s.drop(w)
			}
		}
		return nil
	})
	return Changed{Changed: n.Changed + items.Changed, Gone: n.Gone + items.Gone, Unsaved: items.Unsaved}, err
}

// Unskip puts removed items back, while their transfer is open.
func (s *Service) Unskip(refs []ItemRef) (Changed, error) {
	return s.act(refs, func(p *pending, ids []string, n *Changed) []*pending {
		// A waiting transfer with nothing left has left the queue, and is ending.
		if !s.queue.has(p.rw.id) && s.running[p.rw.id] == nil {
			n.Gone += len(ids)
			return nil
		}
		n.add(p.board.Unskip(ids))
		return nil
	})
}

// Prioritize moves items within their transfer, and whole transfers among the waiting ones. An
// item moved to the top takes its waiting transfer to the front too.
func (s *Service) Prioritize(refs []ItemRef, to QueueMove) (Changed, error) {
	if !to.valid() {
		return Changed{}, fmt.Errorf("unknown move %q", to)
	}
	move := map[string]bool{}
	var said *pending
	n, err := s.act(refs, func(p *pending, ids []string, n *Changed) []*pending {
		var items []string
		for _, id := range ids {
			switch {
			case id != "":
				items = append(items, id)
			case s.queue.has(p.rw.id):
				move[p.rw.id] = true
				n.Changed++
			default:
				n.Gone++
			}
		}
		if len(items) > 0 {
			changed, gone := p.board.Move(items, string(to))
			n.add(changed, gone)
			if to == MoveTop && len(changed) > 0 && s.queue.has(p.rw.id) {
				move[p.rw.id] = true
			}
		}
		// The queue moves once every transfer has been looked at, so that they keep their order.
		if len(move) > 0 && s.queue.moveAll(move, to) {
			said = p
		}
		return nil
	})
	if said != nil {
		s.changed(said.rw.id, StateQueued, said.rw.operation, said.rw.sources, said.rw.destination)
	}
	return n, err
}

// letGo lets a whole transfer run now, although it is held or the queue is paused. Items that
// were held one by one stay held, unless nothing else is left.
func letGo(b *operations.Board) {
	if (b.State().Whole || b.Counts().Waiting == 0) && !b.HoldWaiting(false) {
		b.Hold([]string{""}, false)
	}
	b.IgnorePause()
}

// StartItems starts items at once, even when they are paused or held, each in a slot beyond the
// limit. A waiting transfer of one gets its turn now.
func (s *Service) StartItems(refs []ItemRef) (Changed, error) {
	return s.act(refs, func(p *pending, ids []string, n *Changed) []*pending {
		id, waits := p.rw.id, s.queue.has(p.rw.id)
		// Stop All holds the queue, and nothing starts meanwhile.
		if waits && s.queue.holds > 0 {
			n.Gone += len(ids)
			return nil
		}
		start := false
		var items []string
		for _, item := range ids {
			switch {
			case item != "":
				items = append(items, item)
			case waits || p.board.Idle() || p.board.State().Whole:
				letGo(p.board)
				n.Changed++
				start = true
			default:
				n.Gone++
			}
		}
		if len(items) > 0 {
			changed, gone := p.board.Start(items)
			n.add(changed, gone)
			start = start || len(changed) > 0
		}
		if start && waits {
			if w, ok := s.queue.force(id); ok {
				return []*pending{w}
			}
		}
		return nil
	})
}
