package operations

import (
	"context"
	"slices"
	"testing"
)

func pendingIDs(b *Board) []string {
	items, _ := b.List(Filter{States: []ItemState{ItemWaiting, ItemHeld}}, 0, 0)
	ids := []string{}
	for _, it := range items {
		ids = append(ids, it.ID)
	}
	return ids
}

func TestUnskipPutsItemsBackInPlace(t *testing.T) {
	p := Plan{Steps: make([]Step, 6)}
	for i := range p.Steps {
		p.Steps[i] = Step{Op: OpCopyFile, Src: "/a", SrcRemote: "f", Dst: "/b", DstRemote: "f"}
	}
	b := NewBoard(p)
	b.Move([]string{"5"}, MoveTop)
	b.Hold([]string{"2"}, true)
	want := pendingIDs(b)
	removed := []string{"1", "2", "4", "5"}
	b.Skip(removed)
	changed, gone := b.Unskip(append(removed, "0", "9"))
	if len(changed) != 4 || len(gone) != 2 || !slices.Equal(pendingIDs(b), want) {
		t.Fatal(changed, gone, pendingIDs(b), want)
	}
	if c := b.Counts(); c.Held != 1 || c.Waiting != 5 || c.Skipped != 0 {
		t.Fatalf("%+v", c)
	}
	// Removed one after the other, and put back at once.
	b.Skip([]string{"1"})
	b.Skip([]string{"2"})
	if b.Unskip([]string{"2", "1"}); !slices.Equal(pendingIDs(b), want) {
		t.Fatal(pendingIDs(b), want)
	}
}

func TestUnskipAfterTheEnd(t *testing.T) {
	b := NewBoard(Plan{Steps: []Step{{Op: OpCopyFile, Src: "/a", SrcRemote: "f", Dst: "/b", DstRemote: "f"}}})
	b.Skip([]string{"0"})
	if _, ok := b.Next(context.Background()); ok {
		t.Fatal("an item")
	}
	if changed, gone := b.Unskip([]string{"0"}); len(changed) != 0 || len(gone) != 1 {
		t.Fatal(changed, gone)
	}
}
