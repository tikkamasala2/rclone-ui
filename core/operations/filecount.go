package operations

// FileCount counts the files of a transfer that this board handed out or is still to hand out.
// Whole folders are left out: only rclone knows their files.
func (b *Board) FileCount() (done, all int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	done, all = b.filesDone, b.filesDone+b.filesFailed
	for i, it := range b.steps {
		// What was done before a restart belongs to the transfer that did it.
		if it.Folder || it.State == ItemSkipped || b.doneBefore[i] {
			continue
		}
		all++
		if it.State == ItemDone {
			done++
		}
	}
	for _, list := range [][]*boardItem{b.pending, b.running} {
		for _, it := range list {
			if it.of != nil {
				all++
			}
		}
	}
	return done, all
}

// Copied counts the files of split folders that were copied. A file that was only compared, and
// one that failed, isn't counted.
func (b *Board) Copied() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.filesCopied
}
