package corestate

import (
	"testing"

	"github.com/rclone/rclone-ui/core/bus"
)

func TestSumProgressWhileSomethingIsLeft(t *testing.T) {
	done := bus.TransferProgress{Bytes: 10, TotalBytes: 10, Held: 1}
	if got := SumProgress([]*bus.TransferProgress{&done}).Pct; got != 99 {
		t.Errorf("with a paused item: %d", got)
	}
	growing := bus.TransferProgress{Bytes: 10, TotalBytes: 20, Listing: 1}
	if got := SumProgress([]*bus.TransferProgress{&growing}).Pct; got != -1 {
		t.Errorf("while listing: %d", got)
	}
	known := bus.TransferProgress{Bytes: 5, TotalBytes: 100, SizesKnown: true}
	for _, unknown := range []bus.TransferProgress{{Bytes: 10}, {Items: 4}} {
		if got := SumProgress([]*bus.TransferProgress{&unknown, &known}).Pct; got != -1 {
			t.Errorf("with a transfer without a total: %d", got)
		}
	}
}
