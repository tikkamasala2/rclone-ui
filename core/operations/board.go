package operations

import (
	"context"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/rclone/rclone/fs/fspath"
)

type ItemState string

const (
	ItemWaiting ItemState = "waiting"
	ItemHeld    ItemState = "held"
	ItemListing ItemState = "listing"
	ItemRunning ItemState = "running"
	ItemDone    ItemState = "done"
	ItemFailed  ItemState = "failed"
	ItemSkipped ItemState = "skipped"
)

// The places that Move takes items to.
const (
	MoveTop    = "top"
	MoveUp     = "up"
	MoveDown   = "down"
	MoveBottom = "bottom"
)

// Item is one thing that a transfer still has to do, or has done.
type Item struct {
	ID          string // the step's number, from 0
	Step        int
	Name        string // the last name, for display
	Source      string
	Destination string
	Folder      bool
	Size        int64 // -1 when unknown
	State       ItemState
	// Movable is false when the order belongs to rclone, or the plan's order matters.
	Movable bool
}

// Filter picks the items that List returns. The zero Filter picks all of them.
type Filter struct {
	States []ItemState
	Search string
}

type Counts struct {
	Waiting, Held, Running, Done, Failed, Skipped, Listing int
	WaitingBytes                                           int64
	// SizesKnown is false while a waiting or held item has no size.
	SizesKnown bool
}

const boardVersion = 1

// BoardState is what a board keeps over a restart.
type BoardState struct {
	V       int      `json:"v"`
	Held    []string `json:"held"`
	Skipped []string `json:"skipped"`
	// Order lists the pending items that go first. The others follow in the plan's order.
	Order []string `json:"order"`
	Done  []int    `json:"done"`
	// Whole is set while the whole transfer is held.
	Whole    bool `json:"whole"`
	Restored bool `json:"restored"`
}

type boardItem struct {
	Item
	// start is set by Start until Next takes the item.
	start bool
	// extra is set while the item runs beyond the slot limit.
	extra bool
	// was and before are what Skip found, for Unskip: the state, and the pending order.
	was    ItemState
	before []int
}

// Board holds the items of one transfer, and hands them out to Plan.Run. It never calls out
// while its lock is held, so a caller may hold a lock of its own around any method.
type Board struct {
	mu      sync.Mutex
	items   []*boardItem
	byID    map[string]int
	pending []int // waiting and held items, in the order they run
	running []int // in the order they were taken
	limit   int   // slots, and 0 for no limit
	paused  bool
	whole   bool
	// restored is only carried from Restore to State.
	restored bool
	movable  bool
	// taken is set once Next has handed out an item.
	taken bool
	// exempt is set by IgnorePause, until the next pause.
	exempt bool
	// over is set once Next has said that there is no more. Nothing can be put back then.
	over bool
	// unpausable plans delete, rename or clean up, which the global pause doesn't stop.
	unpausable bool
	wake       chan struct{} // closed and replaced at every change
}

func NewBoard(p Plan) *Board {
	b := &Board{
		byID: map[string]int{}, limit: max(p.Concurrency, 0), wake: make(chan struct{}),
		movable: !p.Whole() && p.Concurrency != 1, unpausable: true,
	}
	for i, s := range p.Steps {
		it := &boardItem{Item: stepBoardItem(i, s)}
		it.Movable = b.movable
		b.byID[it.ID] = i
		b.items = append(b.items, it)
		b.pending = append(b.pending, i)
		switch {
		case s.Rename, s.Op == OpDelete, s.Op == OpDeleteFile, s.Op == OpPurge, s.Op == OpCleanup:
		default:
			b.unpausable = false
		}
	}
	return b
}

func stepBoardItem(i int, s Step) Item {
	it := Item{
		ID: strconv.Itoa(i), Step: i, Source: s.Source(), Folder: s.Folder() || s.Op == OpPurge,
		Size: -1, State: ItemWaiting,
	}
	if s.Dst != "" && s.Src != "" {
		it.Destination = joinFs(s.Dst, s.DstRemote)
	}
	it.Name = lastName(it.Source)
	if s.Op == OpCopyURL {
		it.Source, it.Destination, it.Name = s.URL, it.Source, lastName(it.Source)
	}
	return it
}

func lastName(f string) string {
	p := f
	if parsed, err := fspath.Parse(f); err == nil {
		p = parsed.Path
	}
	if p = strings.TrimRight(p, "/"); p == "" {
		return f
	}
	return path.Base(p)
}

func (b *Board) setLimit(n int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.limit = n
	b.changed()
}

func (b *Board) changed() {
	// With nothing left pending, no hold is left of the whole transfer.
	if len(b.pending) == 0 {
		b.whole = false
	}
	close(b.wake)
	b.wake = make(chan struct{})
}

// claimable returns the place in pending of the item that may run now, or -1. An item that
// Start picked goes first, and needs no free slot.
func (b *Board) claimable() int {
	for at, i := range b.pending {
		if b.items[i].start {
			return at
		}
	}
	if b.paused && !b.unpausable && !b.exempt {
		return -1
	}
	used := 0
	for _, i := range b.running {
		if !b.items[i].extra {
			used++
		}
	}
	if b.limit > 0 && used >= b.limit {
		return -1
	}
	return slices.IndexFunc(b.pending, func(i int) bool { return b.items[i].State == ItemWaiting })
}

// Next waits for an item that may run, and marks it running. It returns false when every item
// is settled, or ctx has ended.
func (b *Board) Next(ctx context.Context) (Item, bool) {
	for {
		b.mu.Lock()
		if ctx.Err() != nil || len(b.pending) == 0 && len(b.running) == 0 {
			b.over = true
			b.mu.Unlock()
			return Item{}, false
		}
		if at := b.claimable(); at >= 0 {
			i := b.pending[at]
			it := b.items[i]
			it.extra, it.start, it.State = it.start, false, ItemRunning
			b.pending = slices.Delete(b.pending, at, at+1)
			b.running = append(b.running, i)
			b.taken = true
			out := it.Item
			b.changed()
			b.mu.Unlock()
			return out, true
		}
		wake := b.wake
		b.mu.Unlock()
		select {
		case <-ctx.Done():
		case <-wake:
		}
	}
}

// Settle records the end of an item that Next returned.
func (b *Board) Settle(id string, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	i, ok := b.byID[id]
	if !ok || b.items[i].State != ItemRunning {
		return
	}
	it := b.items[i]
	it.State, it.extra = ItemDone, false
	if err != nil {
		it.State = ItemFailed
	}
	b.running = slices.DeleteFunc(b.running, func(r int) bool { return r == i })
	b.changed()
}

// SetPaused is the global pause. It has no effect on a plan that deletes, renames or cleans up.
func (b *Board) SetPaused(on bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.paused = on
	if on {
		b.exempt = false
	}
	b.changed()
}

// IgnorePause lets the plan run although the queue is paused, until it is paused again.
func (b *Board) IgnorePause() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.exempt = true
	b.changed()
}

// Pauses reports whether the global pause stops this plan.
func (b *Board) Pauses() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return !b.unpausable && !b.exempt
}

// pendingItem returns the item of id if it is still waiting or held.
func (b *Board) pendingItem(id string) (int, bool) {
	i, ok := b.byID[id]
	if !ok {
		return 0, false
	}
	s := b.items[i].State
	return i, s == ItemWaiting || s == ItemHeld
}

// Hold keeps items from being taken, or lets them go again. The id "" is the whole transfer:
// every pending item. An id is in gone when it isn't pending any more, or the plan's order
// can't change; "" also when a hold finds nothing to keep from starting.
func (b *Board) Hold(ids []string, on bool) (changed, gone []string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	state := ItemWaiting
	if on {
		state = ItemHeld
	}
	set := func(i int) {
		b.items[i].State = state
		if on {
			b.items[i].start = false
		}
	}
	for _, id := range ids {
		if id == "" && b.movable && (b.holdable() || !on && len(b.pending)+len(b.running) > 0) {
			b.whole = on
			for _, i := range b.pending {
				set(i)
			}
			changed = append(changed, id)
			continue
		}
		if i, ok := b.pendingItem(id); ok && b.movable {
			set(i)
			changed = append(changed, id)
		} else {
			gone = append(gone, id)
		}
	}
	b.changed()
	return changed, gone
}

// HoldWaiting holds a whole plan that hasn't started, or lets it go, also one whose order can't
// change. It reports false once Next has handed out an item.
func (b *Board) HoldWaiting(on bool) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.taken || len(b.pending) == 0 {
		return false
	}
	b.whole = on
	for _, i := range b.pending {
		b.items[i].State, b.items[i].start = ItemWaiting, false
		if on {
			b.items[i].State = ItemHeld
		}
	}
	b.changed()
	return true
}

// Skip takes items out of the queue. Unskip can put them back while the plan runs.
func (b *Board) Skip(ids []string) (changed, gone []string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	before := slices.Clone(b.pending)
	for _, id := range ids {
		i, ok := b.pendingItem(id)
		if !ok || !b.movable {
			gone = append(gone, id)
			continue
		}
		b.items[i].was, b.items[i].before = b.items[i].State, before
		b.items[i].State, b.items[i].start = ItemSkipped, false
		b.pending = slices.DeleteFunc(b.pending, func(p int) bool { return p == i })
		changed = append(changed, id)
	}
	b.changed()
	return changed, gone
}

// Move changes the order of pending items: to is one of the Move constants. The items that move
// keep their order among themselves.
func (b *Board) Move(ids []string, to string) (changed, gone []string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	picked := map[int]bool{}
	known := to == MoveTop || to == MoveUp || to == MoveDown || to == MoveBottom
	for _, id := range ids {
		if i, ok := b.pendingItem(id); ok && b.movable && known {
			picked[i] = true
			changed = append(changed, id)
		} else {
			gone = append(gone, id)
		}
	}
	q := b.pending
	switch to {
	case MoveTop, MoveBottom:
		var moved, rest []int
		for _, i := range q {
			if picked[i] {
				moved = append(moved, i)
			} else {
				rest = append(rest, i)
			}
		}
		if to == MoveTop {
			b.pending = append(moved, rest...)
		} else {
			b.pending = append(rest, moved...)
		}
	case MoveUp:
		for at := 1; at < len(q); at++ {
			if picked[q[at]] && !picked[q[at-1]] {
				q[at-1], q[at] = q[at], q[at-1]
			}
		}
	case MoveDown:
		for at := len(q) - 2; at >= 0; at-- {
			if picked[q[at]] && !picked[q[at+1]] {
				q[at], q[at+1] = q[at+1], q[at]
			}
		}
	}
	b.changed()
	return changed, gone
}

// Start lets Next take items at once, even when they are paused or held, and beyond the slot
// limit. A plan that must run in order refuses it, unless it is a single step.
func (b *Board) Start(ids []string) (changed, gone []string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, id := range ids {
		if i, ok := b.pendingItem(id); ok && (b.movable || len(b.items) == 1) {
			b.items[i].start = true
			changed = append(changed, id)
		} else {
			gone = append(gone, id)
		}
	}
	b.changed()
	return changed, gone
}

// List returns a page of the items that f picks: the running ones, then the pending ones in
// their order, then the settled ones. A limit of 0 or less is no limit.
func (b *Board) List(f Filter, offset, limit int) (items []Item, total int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	needle := strings.ToLower(strings.TrimSpace(f.Search))
	items = []Item{}
	add := func(it *boardItem) {
		if len(f.States) > 0 && !slices.Contains(f.States, it.State) {
			return
		}
		if needle != "" && !slices.ContainsFunc([]string{it.Name, it.Source, it.Destination}, func(s string) bool {
			return strings.Contains(strings.ToLower(s), needle)
		}) {
			return
		}
		if total >= offset && (limit <= 0 || len(items) < limit) {
			items = append(items, it.Item)
		}
		total++
	}
	for _, i := range b.running {
		add(b.items[i])
	}
	for _, i := range b.pending {
		add(b.items[i])
	}
	for _, it := range b.items {
		if it.State == ItemDone || it.State == ItemFailed || it.State == ItemSkipped {
			add(it)
		}
	}
	return items, total
}

func (b *Board) Counts() Counts {
	b.mu.Lock()
	defer b.mu.Unlock()
	c := Counts{SizesKnown: true}
	for _, it := range b.items {
		switch it.State {
		case ItemWaiting:
			c.Waiting++
			c.WaitingBytes += max(it.Size, 0)
		case ItemHeld:
			c.Held++
		case ItemListing:
			c.Listing++
		case ItemRunning:
			c.Running++
		case ItemDone:
			c.Done++
		case ItemFailed:
			c.Failed++
		case ItemSkipped:
			c.Skipped++
		}
		if it.Size < 0 && (it.State == ItemWaiting || it.State == ItemHeld) {
			c.SizesKnown = false
		}
	}
	return c
}

// Idle reports that items are pending, but none runs and none may start: the board is paused,
// or only held items are left.
func (b *Board) Idle() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.running) == 0 && len(b.pending) > 0 && b.claimable() < 0
}

func (b *Board) State() BoardState {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := BoardState{
		V: boardVersion, Held: []string{}, Skipped: []string{}, Order: []string{}, Done: []int{},
		Whole: b.whole, Restored: b.restored,
	}
	for i, it := range b.items {
		switch it.State {
		case ItemHeld:
			s.Held = append(s.Held, it.ID)
		case ItemSkipped:
			s.Skipped = append(s.Skipped, it.ID)
		case ItemDone:
			s.Done = append(s.Done, i)
		}
	}
	// The running items come first, because they were taken first. The items at the end that are
	// in the plan's order need no record.
	order := slices.Concat(b.running, b.pending)
	n := max(len(order)-1, 0)
	for n > 0 && order[n-1] < order[n] {
		n--
	}
	for _, i := range order[:n] {
		s.Order = append(s.Order, b.items[i].ID)
	}
	return s
}

// Restore takes on a kept state. It is for a new board, before Plan.Run. Ids that the plan
// doesn't have are ignored, and so is a state of another version.
func (b *Board) Restore(s BoardState) {
	if s.V != boardVersion {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.restored = s.Restored
	for _, i := range s.Done {
		if i >= 0 && i < len(b.items) {
			b.items[i].State = ItemDone
		}
	}
	b.whole = s.Whole
	if !b.movable && s.Whole {
		for _, i := range b.pending {
			b.items[i].State = ItemHeld
		}
	}
	if b.movable {
		for _, id := range s.Skipped {
			if i, ok := b.pendingItem(id); ok {
				b.items[i].State = ItemSkipped
			}
		}
		for _, id := range s.Held {
			if i, ok := b.pendingItem(id); ok {
				b.items[i].State = ItemHeld
			}
		}
	}
	b.pending = slices.DeleteFunc(b.pending, func(i int) bool {
		_, ok := b.pendingItem(b.items[i].ID)
		return !ok
	})
	if b.movable {
		var first []int
		for _, id := range s.Order {
			if i, ok := b.pendingItem(id); ok && !slices.Contains(first, i) {
				first = append(first, i)
			}
		}
		rest := slices.DeleteFunc(b.pending, func(i int) bool { return slices.Contains(first, i) })
		b.pending = append(first, rest...)
	}
	b.changed()
}
