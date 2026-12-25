package transfers

import "slices"

// queue admits work under a limit on how much runs at once, first come, first served. It holds
// what waits, and counts what was admitted until leave gives its slot back. It is not safe for
// concurrent use: the service guards it with its mutex. Its methods return what they admitted,
// which the caller then starts.
type queue[T any] struct {
	// limit is the most that runs at once. 0 means no limit.
	limit   int
	busy    int
	holds   int
	waiting []waiter[T]
}

type waiter[T any] struct {
	id string
	v  T
}

func (q *queue[T]) room() bool { return q.limit <= 0 || q.busy < q.limit }

// enter adds v. It reports true when v is admitted at once: there is room and nothing waits
// before it, or over asks for a slot beyond the limit. Otherwise v waits.
func (q *queue[T]) enter(id string, v T, over bool) bool {
	if over || len(q.waiting) == 0 && q.room() {
		q.busy++
		return true
	}
	q.waiting = append(q.waiting, waiter[T]{id, v})
	return false
}

// leave gives back the slot of something that was admitted.
func (q *queue[T]) leave() []T {
	q.busy--
	return q.admit()
}

// setLimit changes the limit. A lower one takes no slot away from what was admitted.
func (q *queue[T]) setLimit(n int) []T {
	q.limit = max(n, 0)
	return q.admit()
}

// hold keeps what waits from being admitted until the matching unhold.
func (q *queue[T]) hold() { q.holds++ }

func (q *queue[T]) unhold() []T {
	q.holds--
	return q.admit()
}

// remove takes a waiting item out, and reports false when id doesn't wait.
func (q *queue[T]) remove(id string) (v T, ok bool) {
	i := slices.IndexFunc(q.waiting, func(w waiter[T]) bool { return w.id == id })
	if i < 0 {
		return v, false
	}
	v = q.waiting[i].v
	q.waiting = slices.Delete(q.waiting, i, i+1)
	return v, true
}

// drain takes out everything that waits.
func (q *queue[T]) drain() []T {
	var out []T
	for _, w := range q.waiting {
		out = append(out, w.v)
	}
	q.waiting = nil
	return out
}

func (q *queue[T]) admit() []T {
	var out []T
	for q.holds == 0 && len(q.waiting) > 0 && q.room() {
		out = append(out, q.waiting[0].v)
		q.waiting = slices.Delete(q.waiting, 0, 1)
		q.busy++
	}
	return out
}
