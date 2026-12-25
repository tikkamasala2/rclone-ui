package operations

import "slices"

// Holdable reports whether a pause of the whole plan would keep anything from starting: an item
// waits, or a folder is being listed. A running folder is rclone's, and goes on.
func (b *Board) Holdable() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.holdable()
}

func (b *Board) holdable() bool {
	// A restored transfer that waits to be resumed has nothing that a pause would keep back.
	if !b.movable || b.restored && !b.whole {
		return false
	}
	// A step that runs and hasn't said yet whether it is split may turn out to be a folder that
	// is copied as one.
	if slices.ContainsFunc(b.pending, func(it *boardItem) bool { return !it.claimed() && it.State == ItemWaiting }) {
		return true
	}
	// What a listing finds is held with the rest.
	return !b.whole && slices.ContainsFunc(b.folders, func(f *boardFolder) bool { return f.listing })
}

// RunningFolder reports whether a folder is being copied as one, which no pause can stop.
func (b *Board) RunningFolder() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.ContainsFunc(b.running, func(it *boardItem) bool { return it.Folder && !it.deciding })
}
