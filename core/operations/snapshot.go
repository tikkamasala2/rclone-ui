package operations

// CountsAndRunning returns the counts and the running items as they are at one time. Read apart,
// a folder that starts in between is in both, and its size is twice in a total.
func (b *Board) CountsAndRunning() (Counts, []Item) {
	b.mu.Lock()
	defer b.mu.Unlock()
	running, _ := b.list(Filter{States: []ItemState{ItemRunning}}, 0, 0)
	return b.counts(), running
}
