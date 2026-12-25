package operations

// WholeFolders counts the folders that run as one item each: rclone lists, orders and counts their
// files, and the board knows neither how many there are nor their size. open are the ones that
// haven't ended. A folder that was split, or still may be, isn't one, and nor is one that was done
// before a restart: it belongs to the transfer that did it.
func (b *Board) WholeFolders() (open, all int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for i, it := range b.steps {
		ended := it.State == ItemDone || it.State == ItemFailed
		mayBeSplit := it.candidate && !b.noSplit && !ended
		if !it.Folder || it.folder != nil || it.State == ItemSkipped || mayBeSplit || b.doneBefore[i] {
			continue
		}
		all++
		if !ended {
			open++
		}
	}
	return open, all
}
