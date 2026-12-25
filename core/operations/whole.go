package operations

// WholeFolders counts the folders that run as one item each: rclone lists, orders and counts their
// files, and the board knows neither how many there are nor their size. open are the ones that
// haven't ended. A folder that was split, or still may be, isn't one.
func (b *Board) WholeFolders() (open, all int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, it := range b.steps {
		ended := it.State == ItemDone || it.State == ItemFailed
		mayBeSplit := it.candidate && !b.noSplit && !ended
		if !it.Folder || it.folder != nil || it.State == ItemSkipped || mayBeSplit {
			continue
		}
		all++
		if !ended {
			open++
		}
	}
	return open, all
}
