package operations

// Unskip puts removed items back where they were: before the first of the items that followed
// them and still are pending. An id is in gone when it wasn't removed, or the plan has ended.
func (b *Board) Unskip(ids []string) (changed, gone []string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	back := map[int]bool{}
	// The orders that the items were removed from, one for each Skip.
	orders := map[*int][]int{}
	for _, id := range ids {
		i, ok := b.byID[id]
		if !ok || b.over || b.items[i].State != ItemSkipped || back[i] {
			gone = append(gone, id)
			continue
		}
		it := b.items[i]
		back[i] = true
		changed = append(changed, id)
		it.State = ItemWaiting
		if it.was == ItemHeld || b.whole {
			it.State = ItemHeld
		}
		if len(it.before) > 0 {
			orders[&it.before[0]] = it.before
		} else {
			// Removed before a restart, so its place isn't known.
			b.pending = append(b.pending, i)
		}
	}
	for _, order := range orders {
		b.insert(order, back)
	}
	b.changed()
	return changed, gone
}

// insert puts the items of order that are in back, and not pending yet, into pending.
func (b *Board) insert(order []int, back map[int]bool) {
	pending := map[int]bool{}
	for _, i := range b.pending {
		pending[i] = true
	}
	// ahead lists, for each pending item, what goes before it. -1 is the end.
	ahead, next := map[int][]int{}, -1
	for at := len(order) - 1; at >= 0; at-- {
		switch i := order[at]; {
		case pending[i]:
			next = i
		case back[i] && b.items[i].before != nil && &b.items[i].before[0] == &order[0]:
			ahead[next] = append(ahead[next], i)
		}
	}
	var out []int
	add := func(before int) {
		for at := len(ahead[before]) - 1; at >= 0; at-- {
			out = append(out, ahead[before][at])
		}
	}
	for _, i := range b.pending {
		add(i)
		out = append(out, i)
	}
	add(-1)
	b.pending = out
}
