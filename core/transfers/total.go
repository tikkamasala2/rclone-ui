package transfers

import (
	"slices"

	"github.com/rclone/rclone/fs/accounting"

	"github.com/rclone/rclone-ui/core/bus"
	"github.com/rclone/rclone-ui/core/operations"
	"github.com/rclone/rclone-ui/core/rclone"
)

// leftOf is how many bytes the running items still have to transfer. known is false while that
// isn't known of a folder that rclone goes through itself. found is true when rclone has found all
// of every folder that runs whole, so that its own numbers of them are complete.
func leftOf(stats counters, running []operations.Item, whole int, transferring []bus.TransferringFile) (left int64, known, found bool) {
	t, ok := stats.(tally)
	if !ok {
		return leftOfFiles(running, transferring, stats), whole == 0, whole == 0
	}
	steps := t.rec.StepStats()
	if len(steps) == 0 {
		if len(running) == 1 && running[0].Folder && len(t.rec.Steps()) == 1 {
			return t.leftOfFolder(running[0], t.own)
		}
		return leftOfFiles(running, transferring, stats), whole == 0, whole == 0
	}
	known, found = true, true
	for _, s := range steps {
		// A folder's own item comes first among its step's, and is there while it runs whole.
		var mine []operations.Item
		running = slices.DeleteFunc(slices.Clone(running), func(it operations.Item) bool {
			if it.Step == s.Step {
				mine = append(mine, it)
			}
			return it.Step == s.Step
		})
		switch {
		case s.Ended:
		case len(mine) > 0 && mine[0].Folder:
			n, ok, all := t.leftOfFolder(mine[0], s.StatsInfo)
			left, known, found = left+n, known && ok, found && all
		default:
			left += leftOfFiles(mine, inProgress(s.StatsInfo), s)
		}
	}
	// A folder that was taken from the queue a moment ago has no group yet.
	for _, it := range running {
		if it.Folder {
			left, known, found = left+max(it.Size, 0), known && it.Size >= 0, false
		}
	}
	return left + leftOfFiles(running, inProgress(t.own), t.own), known, found
}

// leftOfFolder is what is left of a folder that runs whole. rclone's total grows while it goes
// through the folder, so until it has, the size from before the folder's turn counts, if known.
func (t tally) leftOfFolder(it operations.Item, stats *accounting.StatsInfo) (left int64, known, found bool) {
	// Asked first, so that what is read afterwards is complete when the answer is yes.
	found = t.rec.Found(it.Step)
	done := stats.GetBytes()
	left = max(rclone.StatsOf(stats, true).TotalBytes-done, 0)
	if found {
		return left, true, true
	}
	return max(left, it.Size-done), it.Size >= 0, false
}

// leftOfFiles is what is left of the files in progress, and of the running items that rclone hasn't
// started to count.
func leftOfFiles(running []operations.Item, transferring []bus.TransferringFile, stats counters) (left int64) {
	for _, f := range transferring {
		left += max(f.Size-f.Bytes, 0)
	}
	return left + notStarted(running, transferring, stats)
}

func inProgress(s *accounting.StatsInfo) (files []bus.TransferringFile) {
	for _, f := range rclone.StatsOf(s, false).Transferring {
		files = append(files, bus.TransferringFile{Name: f.Name, Size: f.Size, Bytes: f.Bytes})
	}
	return files
}
