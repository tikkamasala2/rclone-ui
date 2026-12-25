package transfers

import (
	"slices"
	"testing"
)

func TestQueue(t *testing.T) {
	var q queue[string]
	enter := func(id string) bool { return q.enter(id, id, false) }
	admitted := func(step string, got []string, want ...string) {
		t.Helper()
		if !slices.Equal(got, want) {
			t.Fatalf("%s admitted %v, want %v", step, got, want)
		}
	}

	for _, id := range []string{"a", "b", "c"} {
		if !enter(id) {
			t.Fatalf("without a limit, %s waits", id)
		}
	}
	admitted("lowering the limit", q.setLimit(1))
	for _, id := range []string{"d", "e", "f", "g"} {
		if enter(id) {
			t.Fatalf("over the limit, %s doesn't wait", id)
		}
	}
	admitted("the first end", q.leave())
	admitted("the second end", q.leave())
	admitted("the last end over the limit", q.leave(), "d")

	if _, ok := q.remove("e"); !ok {
		t.Fatal("e was not removed")
	}
	if _, ok := q.remove("e"); ok {
		t.Fatal("e was removed twice")
	}
	if _, ok := q.remove("d"); ok {
		t.Fatal("an admitted item was removed")
	}

	q.hold()
	admitted("an end while held", q.leave())
	if enter("h") {
		t.Fatal("h went ahead of the waiting ones")
	}
	admitted("unhold", q.unhold(), "f")

	if !q.enter("over", "over", true) {
		t.Fatal("over the limit on request, it waits")
	}
	admitted("an end above the limit", q.leave())
	admitted("raising the limit", q.setLimit(3), "g", "h")
	if enter("i") {
		t.Fatal("i fits past the limit")
	}
	admitted("removing the limit", q.setLimit(0), "i")

	q.setLimit(1)
	enter("j")
	enter("k")
	admitted("drain", q.drain(), "j", "k")
	admitted("after drain", q.setLimit(0))
}
