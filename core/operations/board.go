package operations

import (
	"context"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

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
	ID          string // the step's number, from 0; "3/docs/a.txt" for a file of step 3
	Step        int
	Name        string // the last name, for display
	Source      string
	Destination string
	Folder      bool
	Size        int64 // -1 when unknown
	State       ItemState
	// Movable is false when the order belongs to rclone, or the plan's order matters.
	Movable bool

	// Next sets expand on a folder step that may be split into its files (Open or Unsplit
	// follows), and file on the item of such a file.
	expand bool
	file   *fileWork
}

// Filter picks the items that List returns. The zero Filter picks all of them.
type Filter struct {
	States []ItemState
	Search string
}

type Counts struct {
	Waiting, Held, Running, Done, Failed, Skipped, Listing int
	// WaitingBytes and HeldBytes are what the items of those states are to transfer.
	WaitingBytes, HeldBytes int64
	// Growing is set while a folder is being listed, or waits to be, so that the number of items
	// isn't known yet.
	Growing bool
	// SizesKnown is false while a waiting or held item has no size.
	SizesKnown bool
}

const boardVersion = 1

const (
	// A transfer holds at most maxListed files of its opened folders at a time. A listing that
	// has reached it goes on below resumeListed.
	maxListed    = 5000
	resumeListed = 2500
	// listFolders is how many folders are listed at a time.
	listFolders = 2
)

// BoardState is what a board keeps over a restart.
type BoardState struct {
	V       int      `json:"v"`
	Held    []string `json:"held"`
	Skipped []string `json:"skipped"`
	// Order lists the pending items that go first. The others follow in the plan's order.
	Order []string `json:"order"`
	Done  []int    `json:"done"`
	// Whole is set while the whole transfer is held.
	Whole bool `json:"whole"`
	// Restored is set on a transfer that came back after the app was closed: nothing of it starts
	// until it is resumed, which leaves the holds of single items.
	Restored bool `json:"restored"`
	// Ran is set when the transfer had started before, so a move may have happened already.
	Ran bool `json:"ran,omitempty"`
	// Finished counts the items that are done, also by the transfers that this one goes on from.
	Finished int `json:"finished,omitempty"`
}

type boardItem struct {
	Item
	// start is set by Start until Next takes the item.
	start bool
	// extra is set while the item runs beyond the slot limit.
	extra bool
	// was and before are what Skip found, for Unskip: the state, and the pending order.
	was    ItemState
	before []*boardItem
	// seq orders the items as the plan and the listings have them.
	seq int

	// candidate is a folder step that may be split. deciding is set while it runs and hasn't
	// said whether it is, and keeps its place in pending.
	candidate, deciding bool
	// folder is set on a step that was split, and stays after it ended.
	folder *boardFolder
	// of is the folder that a file is in.
	of *boardFolder
	// removed lists the files of a split step that were skipped, and are no items any more:
	// their folder has ended, or they were removed before they were listed.
	removed []string
}

// boardFolder is a folder step that was split into its files. While it lists, the step's own item
// stays in pending, as the place before which its files go.
type boardFolder struct {
	step *boardItem
	// listing is set until Listed, and blocked counts the callers of Add that wait for room.
	listing bool
	blocked int
	// open counts the files that haven't settled, running the ones that run, and extra the ones
	// that run beyond the slot limit.
	open, running, extra int
	// files counts the files that were added, or were removed before that. removals counts the
	// ones that are removed now.
	files, removals int
	// finishing is set while the last pass runs, and boost once Start picked the folder.
	finishing, boost, closed bool
}

// Board holds the items of one transfer, and hands them out to Plan.Run. It never calls out
// while its lock is held, so a caller may hold a lock of its own around any method.
type Board struct {
	mu      sync.Mutex
	steps   []*boardItem
	byID    map[string]*boardItem // the steps, and the files that haven't settled
	pending []*boardItem          // waiting and held items, in the order they run
	running []*boardItem          // in the order they were taken
	folders []*boardFolder        // the split folders that haven't ended
	limit   int                   // slots, and 0 for no limit
	paused  bool
	whole   bool
	// restored keeps everything from starting until the transfer is resumed, and ran is carried
	// from Restore.
	restored, ran bool
	journal       Journal
	// wasRestored is set on a board that Restore has set up, and before counts the items that
	// were done before this board, which it has no items of.
	wasRestored bool
	before      int
	// filesCopied counts the settled files that were copied, not only compared.
	filesCopied int
	// doneBefore has the steps that were done before this board.
	doneBefore map[int]bool
	movable    bool
	// rank is the place of each item in a restored order, for the files that are listed later,
	// and ranked names the steps that such a file is in.
	rank   map[string]int
	ranked map[string]bool
	// taken is set once Next has handed out an item.
	taken bool
	// exempt is set by IgnorePause, until the next pause.
	exempt bool
	// over is set once Next has said that there is no more. Nothing can be put back then.
	over bool
	// unpausable plans delete, rename or clean up, which the global pause doesn't stop.
	unpausable bool
	// files counts the unsettled files, and capped stops the listings until there are fewer.
	files                             int
	capped                            bool
	filesDone, filesFailed, filesSkip int
	split                             bool
	// starts is set while a pending item may have been picked by Start.
	starts bool
	// kept holds the states that Restore gave to files which aren't listed yet.
	kept map[string]ItemState
	// disturbed is when the pause or a hold last changed.
	disturbed time.Time
	seq       int
	// noSplit keeps every folder whole.
	noSplit bool
	wake    chan struct{} // closed and replaced at every change
}

func NewBoard(p Plan) *Board {
	b := &Board{
		byID: map[string]*boardItem{}, limit: max(p.Concurrency, 0), wake: make(chan struct{}),
		movable: !p.Whole() && p.Concurrency != 1, unpausable: true, kept: map[string]ItemState{},
		doneBefore: map[int]bool{},
	}
	may := p.mayExpand()
	for i, s := range p.Steps {
		it := &boardItem{Item: stepBoardItem(i, s), seq: i, candidate: b.movable && may[i]}
		it.Movable = b.movable
		b.byID[it.ID] = it
		b.steps = append(b.steps, it)
		b.pending = append(b.pending, it)
		switch {
		case s.Rename, s.Op == OpDelete, s.Op == OpDeleteFile, s.Op == OpPurge, s.Op == OpCleanup:
		default:
			b.unpausable = false
		}
	}
	b.seq = len(p.Steps)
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

// KeepFolders keeps every folder as one item. It is for a new board, before Plan.Run.
func (b *Board) KeepFolders() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.noSplit = true
}

func (b *Board) setLimit(n int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.limit = n
	b.changed()
}

func (b *Board) changed() {
	// With nothing left pending, no hold is left of the whole transfer.
	if len(b.pending) == 0 && len(b.folders) == 0 {
		b.whole, b.restored = false, false
	}
	close(b.wake)
	b.wake = make(chan struct{})
}

// stopped reports whether the global pause keeps new work from starting.
func (b *Board) stopped() bool { return b.paused && !b.unpausable && !b.exempt }

// free reports whether a slot is free.
func (b *Board) free() bool {
	if b.limit <= 0 {
		return true
	}
	used := 0
	for _, it := range b.running {
		if !it.extra {
			used++
		}
	}
	for _, f := range b.folders {
		if f.finishing && !f.boost {
			used++
		}
	}
	return used < b.limit
}

// finishable reports whether f's last pass may start now. It doesn't while the queue is paused
// or the transfer held, and a folder that files were removed from waits until nothing else runs,
// waits or is held, so that the removal can be undone until then.
func (b *Board) finishable(f *boardFolder) bool {
	if f.listing || f.open > 0 || f.finishing || b.whole || b.restored && !f.boost {
		return false
	}
	if f.removals > 0 && b.busy() {
		return false
	}
	return f.boost || !b.stopped() && b.free()
}

// busy reports whether something runs, waits for its turn or is held, so that the transfer goes
// on for now.
func (b *Board) busy() bool {
	for _, f := range b.folders {
		if f.listing || f.finishing {
			return true
		}
	}
	return len(b.running) > 0 || slices.ContainsFunc(b.pending, func(it *boardItem) bool {
		return !it.claimed()
	})
}

func (it *boardItem) claimed() bool {
	return it.deciding || it.State != ItemWaiting && it.State != ItemHeld
}

// claimable returns the item that may run now, or nil, and whether it runs beyond the slot
// limit. An item that Start picked goes first, and needs no free slot.
func (b *Board) claimable() (*boardItem, bool) {
	boosted := false
	for _, f := range b.folders {
		boosted = boosted || f.boost && f.extra == 0
	}
	if b.starts {
		for _, it := range b.pending {
			if it.start && !it.claimed() {
				return it, true
			}
		}
		b.starts = false
	}
	// A folder that Start picked keeps one file running beyond the limit, paused or not.
	if boosted {
		for _, it := range b.pending {
			if it.of != nil && it.of.boost && it.of.extra == 0 && it.State == ItemWaiting {
				return it, true
			}
		}
	}
	if b.restored || b.stopped() || !b.free() {
		return nil, false
	}
	// A folder that only waits for its last pass takes the next slot.
	if slices.ContainsFunc(b.folders, b.finishable) {
		return nil, false
	}
	listers := 0
	for _, f := range b.folders {
		if f.listing {
			listers++
		}
	}
	for _, it := range b.running {
		if it.deciding {
			listers++
		}
	}
	// A folder with a file that had a place of its own is listed first, to give it that place.
	for _, it := range b.pending {
		if it.candidate && !b.noSplit && b.ranked[it.ID] && !it.claimed() && it.State == ItemWaiting &&
			listers < listFolders && b.files < maxListed {
			return it, false
		}
	}
	for _, it := range b.pending {
		if it.claimed() || it.State != ItemWaiting {
			continue
		}
		if it.candidate && !b.noSplit && (listers >= listFolders || b.files >= maxListed) {
			continue
		}
		return it, false
	}
	return nil, false
}

// Next waits for an item that may run, and marks it running. It returns false when every item
// is settled, or ctx has ended.
func (b *Board) Next(ctx context.Context) (Item, bool) {
	for {
		b.mu.Lock()
		if ctx.Err() != nil || !b.open() {
			b.over = true
			b.mu.Unlock()
			return Item{}, false
		}
		if it, extra := b.claimable(); it != nil {
			it.extra, it.start, it.State = extra, false, ItemRunning
			expand := it.candidate && !b.noSplit
			if expand {
				it.deciding = true
			} else {
				b.pending = without(b.pending, it)
			}
			b.running = append(b.running, it)
			b.taken = true
			if f := it.of; f != nil {
				f.running++
				if extra {
					f.extra++
				}
			}
			out := it.Item
			out.expand = expand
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

func without(items []*boardItem, it *boardItem) []*boardItem {
	if at := slices.Index(items, it); at >= 0 {
		return slices.Delete(items, at, at+1)
	}
	return items
}

// Settle records the end of an item that Next returned. For a split step it is the end of the
// whole folder, after Drain or Finish.
func (b *Board) Settle(id string, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	it, ok := b.byID[id]
	if !ok {
		return
	}
	split := it.folder != nil && !it.folder.closed
	if it.State != ItemRunning && !split {
		return
	}
	extra := it.extra
	it.State, it.extra, it.deciding = ItemDone, false, false
	if err != nil {
		it.State = ItemFailed
	}
	b.running = without(b.running, it)
	b.pending = without(b.pending, it)
	if split {
		b.forget(it.folder)
		it.folder.closed, it.folder.listing, it.folder.finishing = true, false, false
		b.folders = slices.DeleteFunc(b.folders, func(f *boardFolder) bool { return f == it.folder })
	}
	if f := it.of; f != nil {
		delete(b.byID, id)
		delete(b.rank, id)
		if w := it.Item.file; err == nil && w != nil && w.copied {
			b.filesCopied++
		}
		// An order that Skip keeps may still hold the item.
		it.Item.file, it.before = nil, nil
		f.open--
		f.running--
		b.files--
		if extra {
			f.extra--
		}
		if err != nil {
			b.filesFailed++
		} else {
			b.filesDone++
		}
	}
	b.changed()
}

// forget lets go of the removed files of a folder that ends, and keeps their names.
func (b *Board) forget(f *boardFolder) {
	for id, it := range b.byID {
		if it.of == f && it.State == ItemSkipped {
			f.step.removed = append(f.step.removed, it.Item.file.remote)
			it.Item.file, it.before = nil, nil
			delete(b.byID, id)
		}
	}
	slices.Sort(f.step.removed)
}

// Unsplit says that a step from Next runs as one. It returns false, and puts the step back as
// held, when files of it or the whole transfer are held: run as one, they would be copied.
func (b *Board) Unsplit(id string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	it, ok := b.byID[id]
	if !ok || !it.deciding {
		return true
	}
	held := b.holdKept(it) || b.whole && !it.extra
	it.deciding, it.candidate = false, false
	if held {
		it.State, it.extra = ItemHeld, false
		b.running = without(b.running, it)
	} else {
		b.pending = without(b.pending, it)
	}
	b.changed()
	return !held
}

// holdKept forgets the holds that Restore kept for files of the step it, and reports whether
// there were any.
func (b *Board) holdKept(it *boardItem) bool {
	held := false
	for id, state := range b.kept {
		if step, _, _ := strings.Cut(id, "/"); step == it.ID && state == ItemHeld {
			delete(b.kept, id)
			held = true
		}
	}
	return held
}

// Open says that a step from Next is split. It gives its slot back, and takes files until Listed.
func (b *Board) Open(id string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	it, ok := b.byID[id]
	if !ok || !it.deciding {
		return
	}
	it.folder = &boardFolder{step: it, listing: true, boost: it.extra}
	it.deciding, it.extra, it.State = false, false, ItemListing
	it.Movable = false
	b.running = without(b.running, it)
	b.folders = append(b.folders, it.folder)
	b.split = true
	b.changed()
}

// Add puts a listed file of the open folder step into the queue. It waits while the transfer
// holds too many files, and returns false when ctx has ended, or the file isn't to be copied
// because it was removed from the queue before.
func (b *Board) Add(ctx context.Context, step string, file Item, work *fileWork) bool {
	for {
		b.mu.Lock()
		s, ok := b.byID[step]
		if !ok || s.folder == nil || s.folder.closed || ctx.Err() != nil {
			b.mu.Unlock()
			return false
		}
		f := s.folder
		if b.files >= maxListed {
			b.capped = true
		} else if b.files < resumeListed {
			b.capped = false
		}
		if !b.capped {
			added := b.add(f, file, work)
			b.mu.Unlock()
			return added
		}
		// A listing that waits lets the transfer count as idle.
		f.blocked++
		wake := b.wake
		b.mu.Unlock()
		select {
		case <-ctx.Done():
		case <-wake:
		}
		b.mu.Lock()
		f.blocked--
		b.mu.Unlock()
	}
}

func (b *Board) add(f *boardFolder, file Item, work *fileWork) bool {
	file.ID = f.step.ID + "/" + work.remote
	file.Step, file.State, file.Movable = f.step.Step, ItemWaiting, true
	if _, ok := b.byID[file.ID]; ok {
		return false
	}
	if _, removed := slices.BinarySearch(f.step.removed, work.remote); removed {
		return false
	}
	if b.kept[file.ID] == ItemHeld {
		delete(b.kept, file.ID)
		file.State = ItemHeld
	}
	if b.whole {
		file.State = ItemHeld
	}
	file.file = work
	b.seq++
	it := &boardItem{Item: file, seq: b.seq, of: f}
	at := slices.Index(b.pending, f.step)
	if r, ok := b.rank[file.ID]; ok {
		at = slices.IndexFunc(b.pending, func(p *boardItem) bool {
			other, ranked := b.rank[p.ID]
			return !p.claimed() && (!ranked || other > r)
		})
	}
	if at < 0 {
		at = len(b.pending)
	}
	b.pending = slices.Insert(b.pending, at, it)
	b.byID[it.ID] = it
	f.open++
	f.files++
	b.files++
	b.changed()
	return true
}

// Listed says that a folder has all its files.
func (b *Board) Listed(id string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if it, ok := b.byID[id]; ok && it.folder != nil {
		it.folder.listing = false
		b.pending = without(b.pending, it)
		b.changed()
	}
}

// Relist takes a folder that Finish returned for back to listing, so that it takes files again.
// Listed ends this.
func (b *Board) Relist(id string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	it, ok := b.byID[id]
	if !ok || it.folder == nil || it.folder.closed {
		return
	}
	it.folder.finishing, it.folder.listing = false, true
	if !slices.Contains(b.pending, it) {
		b.pending = append(b.pending, it)
	}
	b.changed()
}

// Emptied reports whether every file of a split step was removed from the queue.
func (b *Board) Emptied(id string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	it, ok := b.byID[id]
	if !ok || it.folder == nil {
		return false
	}
	return it.folder.removals > 0 && it.folder.removals == it.folder.files
}

// Finish waits until every file of the folder has settled and its last pass may start, which
// then takes a slot. It returns false when ctx has ended.
func (b *Board) Finish(ctx context.Context, id string) bool {
	for {
		b.mu.Lock()
		it, ok := b.byID[id]
		if !ok || it.folder == nil || it.folder.closed || ctx.Err() != nil {
			b.mu.Unlock()
			return false
		}
		if b.finishable(it.folder) {
			it.folder.finishing = true
			b.changed()
			b.mu.Unlock()
			return true
		}
		wake := b.wake
		b.mu.Unlock()
		select {
		case <-ctx.Done():
		case <-wake:
		}
	}
}

// Drain takes a folder's files that haven't started out of the queue, because the folder won't
// go on, and waits for the running ones to settle. It counts the ones it took as failed.
func (b *Board) Drain(id string) {
	for {
		b.mu.Lock()
		it, ok := b.byID[id]
		if !ok || it.folder == nil || it.folder.closed {
			b.mu.Unlock()
			return
		}
		f := it.folder
		n := len(b.pending)
		b.pending = slices.DeleteFunc(b.pending, func(p *boardItem) bool {
			if p.of != f {
				return false
			}
			delete(b.byID, p.ID)
			f.open--
			b.files--
			b.filesFailed++
			return true
		})
		if n != len(b.pending) {
			b.changed()
		}
		if f.running == 0 {
			b.mu.Unlock()
			return
		}
		wake := b.wake
		b.mu.Unlock()
		<-wake
	}
}

// Removed returns the files of a split step that were skipped, by their path in the folder.
func (b *Board) Removed(id string) []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	it, ok := b.byID[id]
	if !ok {
		return nil
	}
	removed := slices.Clone(it.removed)
	for _, file := range b.byID {
		if file.of != nil && file.of == it.folder && file.State == ItemSkipped {
			removed = append(removed, file.Item.file.remote)
		}
	}
	slices.Sort(removed)
	return removed
}

// Listing reports whether a folder is still being listed.
func (b *Board) Listing() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.ContainsFunc(b.folders, func(f *boardFolder) bool { return f.listing })
}

// Stale reports whether the pause or a hold changed at or after t.
func (b *Board) Stale(t time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return !b.disturbed.Before(t)
}

// Split reports whether a folder was split into its files.
func (b *Board) Split() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.split
}

// SetPaused is the global pause. It has no effect on a plan that deletes, renames or cleans up.
func (b *Board) SetPaused(on bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.paused != on {
		b.disturbed = time.Now()
	}
	b.paused = on
	if on {
		b.exempt = false
		b.unboost()
	}
	b.changed()
}

// unboost ends what Start did for a folder: a later pause or hold applies to it again.
func (b *Board) unboost() {
	for _, f := range b.folders {
		f.boost = false
	}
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

// liftRestored ends the wait of a restored transfer. It reports that nothing else is to be let
// go: the items that were paused one by one stay paused, also when no other is left.
func (b *Board) liftRestored() bool {
	if !b.restored {
		return false
	}
	b.restored = false
	return !b.whole
}

// LiftRestored ends the wait of a restored transfer and keeps every pause that the user made, also
// one of the whole transfer. It reports whether the transfer was waiting.
func (b *Board) LiftRestored() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.restored {
		return false
	}
	b.restored = false
	b.changed()
	return true
}

// shown is the state that an item is listed and counted with. What waits for a restored transfer
// to be resumed counts as held.
func (b *Board) shown(it *boardItem) ItemState {
	if b.restored && it.State == ItemWaiting && !it.start && !it.deciding {
		return ItemHeld
	}
	return it.State
}

// FinishedBefore counts the items that were done before this board, which are none of its own.
func (b *Board) FinishedBefore() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.before
}

// OwnHeld counts the items that the user has paused, one by one or with the whole transfer.
func (b *Board) OwnHeld() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := 0
	for _, it := range b.pending {
		if !it.claimed() && (it.State == ItemHeld || b.whole) {
			n++
		}
	}
	for _, state := range b.kept {
		if state == ItemHeld {
			n++
		}
	}
	return n
}

// Ran reports whether the board was restored from a transfer that had started.
func (b *Board) Ran() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.ran
}

// pendingItem returns the item of id if it is still waiting or held.
func (b *Board) pendingItem(id string) (*boardItem, bool) {
	it, ok := b.byID[id]
	if !ok || it.claimed() {
		return nil, false
	}
	return it, true
}

func (b *Board) hold(it *boardItem, on bool) {
	if on {
		it.State, it.start = ItemHeld, false
	} else {
		it.State = ItemWaiting
	}
}

// open reports whether anything is left to do.
func (b *Board) open() bool { return len(b.pending)+len(b.running)+len(b.folders) > 0 }

// Hold keeps items from being taken, or lets them go again. The id "" is the whole transfer:
// every pending item. An id is in gone when it isn't pending any more, or the plan's order
// can't change; "" also when a hold finds nothing to keep from starting.
func (b *Board) Hold(ids []string, on bool) (changed, gone []string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, id := range ids {
		if id == "" && !on && b.liftRestored() {
			changed = append(changed, id)
			continue
		}
		if id == "" && b.movable && (b.holdable() || !on && b.open()) {
			b.whole = on
			if on {
				b.unboost()
			}
			for _, it := range b.pending {
				if !it.claimed() {
					b.hold(it, on)
				}
			}
			changed = append(changed, id)
			continue
		}
		if it, ok := b.pendingItem(id); ok && b.movable {
			b.hold(it, on)
			changed = append(changed, id)
		} else {
			gone = append(gone, id)
		}
	}
	b.disturbed = time.Now()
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
	if !on && b.liftRestored() {
		b.changed()
		return true
	}
	b.whole = on
	for _, it := range b.pending {
		it.start = false
		b.hold(it, on)
	}
	b.changed()
	return true
}

// Skip takes items out of the queue. Unskip can put them back while the plan runs.
func (b *Board) Skip(ids []string) (changed, gone []string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	before := slices.Clone(b.pending)
	out := map[*boardItem]bool{}
	for _, id := range ids {
		it, ok := b.pendingItem(id)
		if !ok || !b.movable || out[it] {
			gone = append(gone, id)
			continue
		}
		it.was, it.before = it.State, before
		it.State, it.start = ItemSkipped, false
		delete(b.rank, id)
		out[it] = true
		changed = append(changed, id)
		if f := it.of; f != nil {
			f.removals++
			f.open--
			b.files--
			b.filesSkip++
		}
	}
	if len(out) > 0 {
		b.pending = slices.DeleteFunc(b.pending, func(p *boardItem) bool { return out[p] })
		// Removing everything that waited removes the pause of the whole transfer with it.
		if !slices.ContainsFunc(b.pending, func(p *boardItem) bool { return !p.claimed() }) &&
			!slices.ContainsFunc(b.folders, func(f *boardFolder) bool { return f.listing }) {
			b.whole = false
		}
	}
	b.changed()
	return changed, gone
}

// Move changes the order of pending items: to is one of the Move constants. The items that move
// keep their order among themselves.
func (b *Board) Move(ids []string, to string) (changed, gone []string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	picked := map[*boardItem]bool{}
	known := to == MoveTop || to == MoveUp || to == MoveDown || to == MoveBottom
	for _, id := range ids {
		if it, ok := b.pendingItem(id); ok && b.movable && known {
			picked[it] = true
			changed = append(changed, id)
			delete(b.rank, id)
		} else {
			gone = append(gone, id)
		}
	}
	switch to {
	case MoveTop, MoveBottom:
		var moved, rest []*boardItem
		for _, it := range b.pending {
			if picked[it] {
				moved = append(moved, it)
			} else {
				rest = append(rest, it)
			}
		}
		if to == MoveTop {
			b.pending = append(moved, rest...)
		} else {
			b.pending = append(rest, moved...)
		}
	case MoveUp, MoveDown:
		// One step is one of the items that the user sees as pending.
		var q []*boardItem
		var places []int
		for at, it := range b.pending {
			if !it.claimed() {
				q, places = append(q, it), append(places, at)
			}
		}
		if to == MoveUp {
			for at := 1; at < len(q); at++ {
				if picked[q[at]] && !picked[q[at-1]] {
					q[at-1], q[at] = q[at], q[at-1]
				}
			}
		} else {
			for at := len(q) - 2; at >= 0; at-- {
				if picked[q[at]] && !picked[q[at+1]] {
					q[at], q[at+1] = q[at+1], q[at]
				}
			}
		}
		for i, at := range places {
			b.pending[at] = q[i]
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
		if it, ok := b.pendingItem(id); ok && (b.movable || len(b.steps) == 1) {
			it.start, b.starts = true, true
			changed = append(changed, id)
		} else {
			gone = append(gone, id)
		}
	}
	b.changed()
	return changed, gone
}

// visible reports whether a split step is listed as an item: while it lists, and while only its
// last pass is left.
func (it *boardItem) visible() bool {
	f := it.folder
	return f == nil || !f.closed && (f.listing || f.open == 0)
}

// List returns a page of the items that f picks: the running ones, then the pending ones in
// their order, then the settled steps. A limit of 0 or less is no limit.
func (b *Board) List(f Filter, offset, limit int) (items []Item, total int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.list(f, offset, limit)
}

func (b *Board) list(f Filter, offset, limit int) (items []Item, total int) {
	needle := strings.ToLower(strings.TrimSpace(f.Search))
	items = []Item{}
	add := func(it *boardItem) {
		state := b.shown(it)
		if len(f.States) > 0 && !slices.Contains(f.States, state) {
			return
		}
		if needle != "" && !slices.ContainsFunc([]string{it.Name, it.Source, it.Destination}, func(s string) bool {
			return strings.Contains(strings.ToLower(s), needle)
		}) {
			return
		}
		if total >= offset && (limit <= 0 || len(items) < limit) {
			out := it.Item
			out.file, out.State = nil, state
			items = append(items, out)
		}
		total++
	}
	for _, it := range b.running {
		add(it)
	}
	for _, it := range b.pending {
		if !it.deciding {
			add(it)
		}
	}
	// A folder that has left pending and waits only for its last pass, which a hold or the
	// pause keeps from starting.
	for _, folder := range b.folders {
		if !folder.listing && folder.open == 0 {
			it := *folder.step
			switch {
			case folder.finishing:
			case b.whole || b.restored:
				it.State = ItemHeld
			case b.stopped():
				it.State = ItemWaiting
			}
			add(&it)
		}
	}
	for _, it := range b.steps {
		if it.State == ItemDone || it.State == ItemFailed || it.State == ItemSkipped {
			add(it)
		}
	}
	return items, total
}

// unrun returns the steps that haven't run: waiting, held, skipped or done before a restart.
func (b *Board) unrun() []Item {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []Item
	for _, it := range b.steps {
		switch it.State {
		case ItemWaiting, ItemHeld, ItemSkipped, ItemDone:
			out = append(out, it.Item)
		}
	}
	return out
}

// Counts counts the items. A split folder is its files; without any, it is one item.
func (b *Board) Counts() Counts {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.counts()
}

func (b *Board) counts() Counts {
	c := Counts{SizesKnown: true, Done: b.before + b.filesDone, Failed: b.filesFailed, Skipped: b.filesSkip}
	// A file that only waits for its comparison most likely transfers nothing.
	bytes := func(it *boardItem) int64 {
		if it.Item.file != nil && it.Item.file.check {
			return 0
		}
		return max(it.Size, 0)
	}
	count := func(it *boardItem) {
		state := b.shown(it)
		switch state {
		case ItemWaiting:
			c.Waiting++
			c.WaitingBytes += bytes(it)
		case ItemHeld:
			c.Held++
			c.HeldBytes += bytes(it)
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
	for _, it := range b.steps {
		if it.folder == nil || it.folder.files == 0 {
			count(it)
		}
		if it.folder == nil && it.candidate && !b.noSplit &&
			(it.State == ItemWaiting || it.State == ItemHeld || it.State == ItemRunning) {
			c.Growing = true
		}
	}
	// Skipped files are in filesSkip.
	for _, it := range b.pending {
		if it.of != nil {
			count(it)
		}
	}
	for _, it := range b.running {
		if it.of != nil {
			count(it)
		}
	}
	for _, f := range b.folders {
		if f.listing {
			c.SizesKnown, c.Growing = false, true
		}
	}
	return c
}

// Idle reports that items are pending, but none runs and none may start: the board is paused,
// or only held items are left. A folder that is being listed is not idle.
func (b *Board) Idle() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.running) > 0 || !b.open() {
		return false
	}
	for _, f := range b.folders {
		if f.finishing || f.listing && f.blocked == 0 || b.finishable(f) {
			return false
		}
	}
	it, _ := b.claimable()
	return it == nil
}

func (b *Board) State() BoardState {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := BoardState{
		V: boardVersion, Held: []string{}, Skipped: []string{}, Order: []string{}, Done: []int{},
		Whole: b.whole, Restored: b.restored, Ran: b.ran, Finished: b.before + b.filesDone,
	}
	held := func(it *boardItem) {
		if it.State == ItemHeld {
			s.Held = append(s.Held, it.ID)
		}
	}
	for i, it := range b.steps {
		held(it)
		switch it.State {
		case ItemSkipped:
			s.Skipped = append(s.Skipped, it.ID)
		case ItemDone:
			s.Done = append(s.Done, i)
			if it.folder == nil || it.folder.files == 0 {
				s.Finished++
			}
		}
		for _, remote := range it.removed {
			s.Skipped = append(s.Skipped, it.ID+"/"+remote)
		}
	}
	for _, it := range b.pending {
		if it.of != nil {
			held(it)
		}
	}
	var removed []string
	for id, it := range b.byID {
		if it.of != nil && it.State == ItemSkipped {
			removed = append(removed, id)
		}
	}
	slices.Sort(removed)
	s.Skipped = append(s.Skipped, removed...)
	// What Restore kept for files that aren't listed yet.
	for _, id := range slices.Sorted(maps.Keys(b.kept)) {
		if b.kept[id] == ItemSkipped {
			s.Skipped = append(s.Skipped, id)
		} else {
			s.Held = append(s.Held, id)
		}
	}
	// The running items come first, because they were taken first. The items at the end that are
	// in the plan's order need no record.
	var order []*boardItem
	order = append(order, b.running...)
	for _, it := range b.pending {
		if !it.claimed() {
			order = append(order, it)
		}
	}
	// The restored places of files that aren't listed yet go between the others.
	var unlisted []string
	for id := range b.rank {
		if _, _, isFile := strings.Cut(id, "/"); isFile && b.byID[id] == nil {
			unlisted = append(unlisted, id)
		}
	}
	slices.SortFunc(unlisted, func(x, y string) int { return b.rank[x] - b.rank[y] })
	n := max(len(order)-1, 0)
	for n > 0 && order[n-1].seq < order[n].seq {
		n--
	}
	if len(unlisted) > 0 {
		n = len(order)
	}
	for _, it := range order[:n] {
		if r, ok := b.rank[it.ID]; ok {
			for len(unlisted) > 0 && b.rank[unlisted[0]] < r {
				s.Order, unlisted = append(s.Order, unlisted[0]), unlisted[1:]
			}
		}
		s.Order = append(s.Order, it.ID)
	}
	s.Order = append(s.Order, unlisted...)
	return s
}

// Restore takes on a kept state. It is for a new board, after KeepFolders and before Plan.Run.
// Ids that the plan doesn't have are ignored, and so is a state of another version. The ids of
// files are applied when the files are listed.
func (b *Board) Restore(s BoardState) {
	if s.V != boardVersion {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.restored, b.ran, b.wasRestored = s.Restored, s.Ran, true
	for _, i := range s.Done {
		if i >= 0 && i < len(b.steps) {
			b.steps[i].State = ItemDone
			b.doneBefore[i] = true
			s.Finished--
		}
	}
	b.before = max(s.Finished, 0)
	b.whole = s.Whole
	set := func(ids []string, state ItemState) {
		for _, id := range ids {
			step, remote, isFile := strings.Cut(id, "/")
			if it, ok := b.pendingItem(id); ok {
				it.State = state
			} else if it := b.byID[step]; isFile && it != nil {
				if state == ItemSkipped {
					it.removed = append(it.removed, remote)
					b.filesSkip++
				} else {
					b.kept[id] = state
				}
			}
		}
	}
	// A folder that may be split is listed under a whole hold, which holds what is found.
	if s.Whole {
		for _, it := range b.pending {
			if !it.candidate || b.noSplit {
				it.State = ItemHeld
			}
		}
	}
	if b.movable {
		set(s.Held, ItemHeld)
		set(s.Skipped, ItemSkipped)
		for _, it := range b.steps {
			slices.Sort(it.removed)
			it.removed = slices.Compact(it.removed)
			// A folder that runs as one is held when any file of it was.
			if (b.noSplit || !it.candidate) && b.holdKept(it) && it.State == ItemWaiting {
				it.State = ItemHeld
			}
		}
	}
	b.pending = slices.DeleteFunc(b.pending, func(it *boardItem) bool {
		return it.State != ItemWaiting && it.State != ItemHeld
	})
	if b.movable {
		b.rank, b.ranked = map[string]int{}, map[string]bool{}
		first := map[*boardItem]bool{}
		var order []*boardItem
		for at, id := range s.Order {
			b.rank[id] = at
			if step, _, isFile := strings.Cut(id, "/"); isFile {
				b.ranked[step] = true
			}
			if it, ok := b.pendingItem(id); ok && !first[it] {
				first[it] = true
				order = append(order, it)
			}
		}
		for _, it := range b.pending {
			if !first[it] {
				order = append(order, it)
			}
		}
		b.pending = order
	}
	b.changed()
}
