package operations

// Unskip puts removed items back where they were: before the first of the items that followed
// them and still are pending. An id is in gone when it wasn't removed, or the plan, or the
// file's folder, has gone past it.
func (b *Board) Unskip(ids []string) (changed, gone []string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	back := map[*boardItem]bool{}
	// The orders that the items were removed from, one for each Skip.
	orders := map[**boardItem][]*boardItem{}
	for _, id := range ids {
		it, ok := b.byID[id]
		if !ok || b.over || it.State != ItemSkipped || back[it] || it.of != nil && (it.of.finishing || it.of.closed) {
			gone = append(gone, id)
			continue
		}
		back[it] = true
		changed = append(changed, id)
		it.State = ItemWaiting
		if it.was == ItemHeld || b.whole {
			it.State = ItemHeld
		}
		if f := it.of; f != nil {
			f.removals--
			f.open++
			b.files++
			b.filesSkip--
		}
		if len(it.before) > 0 {
			orders[&it.before[0]] = it.before
		} else {
			// Removed before a restart, so its place isn't known.
			b.pending = append(b.pending, it)
		}
	}
	for _, order := range orders {
		b.insert(order, back)
	}
	b.changed()
	return changed, gone
}

// insert puts the items of order that are in back, and not pending yet, into pending.
func (b *Board) insert(order []*boardItem, back map[*boardItem]bool) {
	pending := map[*boardItem]bool{}
	for _, it := range b.pending {
		pending[it] = true
	}
	// ahead lists, for each pending item, what goes before it. nil is the end.
	ahead := map[*boardItem][]*boardItem{}
	var next *boardItem
	for at := len(order) - 1; at >= 0; at-- {
		switch it := order[at]; {
		case pending[it]:
			next = it
		case back[it] && len(it.before) > 0 && &it.before[0] == &order[0]:
			ahead[next] = append(ahead[next], it)
		}
	}
	var out []*boardItem
	add := func(before *boardItem) {
		for at := len(ahead[before]) - 1; at >= 0; at-- {
			out = append(out, ahead[before][at])
		}
	}
	for _, it := range b.pending {
		add(it)
		out = append(out, it)
	}
	add(nil)
	b.pending = out
}
