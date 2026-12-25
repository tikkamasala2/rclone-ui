package app

import (
	"testing"

	"github.com/rclone/rclone-ui/core/bus"
	"github.com/rclone/rclone-ui/core/operations"
	"github.com/rclone/rclone-ui/core/transfers"
)

func TestTrayTransfers(t *testing.T) {
	eta := int64(180)
	photos := func(p *bus.TransferProgress) transfers.Transfer {
		return transfers.Transfer{ID: "t1", Operation: operations.OperationCopy, Sources: []string{"gdrive:Photos"}, Destination: "/Users/me/Photos", Live: p}
	}
	docs := func(p *bus.TransferProgress) transfers.Transfer {
		return transfers.Transfer{ID: "t2", Operation: operations.OperationSync, Sources: []string{"/Users/me/Documents"}, Destination: "s3:backup", Live: p}
	}
	for _, c := range []struct {
		ts   []transfers.Transfer
		want string
	}{
		{nil, ""},
		{[]transfers.Transfer{photos(&bus.TransferProgress{Bytes: 42, TotalBytes: 100, Speed: 2 << 20, ETASeconds: &eta})},
			"History (1 running · 42%) | t1 Copy gdrive:Photos → /Users/me/Photos · 42% · 2 MB/s · 3 min left"},
		{[]transfers.Transfer{photos(&bus.TransferProgress{Bytes: 10, TotalBytes: 100}), docs(&bus.TransferProgress{Bytes: 290, TotalBytes: 300})},
			"History (2 running · 75%) | t1 Copy gdrive:Photos → /Users/me/Photos · 10% | t2 Sync /Users/me/Documents → s3:backup · 96%"},
		{[]transfers.Transfer{photos(&bus.TransferProgress{})},
			"History (1 running) | t1 Copy gdrive:Photos → /Users/me/Photos"},
		{[]transfers.Transfer{photos(&bus.TransferProgress{Bytes: 42, TotalBytes: 100}), docs(&bus.TransferProgress{TotalBytes: 100, Watcher: true})},
			"History (1 running · 42%) | t1 Copy gdrive:Photos → /Users/me/Photos · 42%"},
		{[]transfers.Transfer{docs(&bus.TransferProgress{Watcher: true})}, ""},
		{[]transfers.Transfer{photos(nil)}, ""},
		// Paused with nothing in progress: not running at 0 B/s.
		{[]transfers.Transfer{photos(&bus.TransferProgress{Bytes: 42, TotalBytes: 100, Paused: true})},
			"History (1 paused) | t1 Copy gdrive:Photos → /Users/me/Photos · Paused"},
		{[]transfers.Transfer{photos(&bus.TransferProgress{Bytes: 42, TotalBytes: 100, Paused: true}), docs(&bus.TransferProgress{Bytes: 3, TotalBytes: 4})},
			"History (1 running · 75%) | t1 Copy gdrive:Photos → /Users/me/Photos · Paused | t2 Sync /Users/me/Documents → s3:backup · 75%"},
	} {
		label, rows, _ := trayTransfers(c.ts)
		got := label
		for _, r := range rows {
			got += " | " + r.ID + " " + r.Label
		}
		if got != c.want {
			t.Errorf("got  %q\nwant %q", got, c.want)
		}
	}
}
