package transfers

import "github.com/rclone/rclone-ui/core/bus"

// A file whose bytes have all been read can stay open for a long time: rclone waits for the
// destination to store it, compares hashes (an SFTP server computes them by reading the whole
// file) and renames it. rclone says nothing of which, and gives no share of it, so the pages only
// say since when the file has been finishing.

// markFinishing sets FinishingSince on the files of p that are finishing, and on p while nothing
// else is left of it. since holds when each one was first seen so, and the return value takes its
// place at the next tick. Times are in Unix milliseconds.
func markFinishing(p *bus.TransferProgress, since map[string]int64, now int64) map[string]int64 {
	next := map[string]int64{}
	var first int64
	all := len(p.Transferring) > 0
	for i := range p.Transferring {
		f := &p.Transferring[i]
		if f.Size <= 0 || f.Bytes < f.Size {
			all = false
			continue
		}
		at, ok := since[f.Name]
		if !ok {
			at = now
		}
		next[f.Name], f.FinishingSince, f.Speed = at, at, 0
		if first == 0 || at < first {
			first = at
		}
	}
	// A folder's total counts the files that rclone still queues, so the bytes reach it last.
	// Without a total, which is 0 then, held items are still left.
	reached := p.Bytes >= p.TotalBytes && (p.SizesKnown || p.Held == 0)
	if all && len(p.Checking) == 0 && p.Waiting == 0 && p.Listing == 0 && reached {
		p.FinishingSince, p.Speed, p.ETASeconds, p.Pct = first, 0, nil, min(p.Pct, 99)
	}
	return next
}
