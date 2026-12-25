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
	return b.movable && slices.ContainsFunc(b.pending, func(i int) bool { return b.items[i].State != ItemHeld })
}

// RunningFolder reports whether a folder is being copied as one, which no pause can stop.
func (b *Board) RunningFolder() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.ContainsFunc(b.running, func(i int) bool { return b.items[i].Folder })
}
