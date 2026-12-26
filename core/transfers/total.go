package transfers

import (
	"slices"

	"github.com/rclone/rclone/fs/accounting"

	"github.com/rclone/rclone-ui/core/bus"
	"github.com/rclone/rclone-ui/core/operations"
	"github.com/rclone/rclone-ui/core/rclone"
)

// leftOf is how many bytes the running items still have to transfer, each looked for among the
// files of its own folder. What rclone still queues of a folder that runs whole isn't in it.
func leftOf(stats counters, running []operations.Item, transferring []bus.TransferringFile) (left int64) {
	t, _ := stats.(tally)
	var steps []operations.StepStats
	if t.rec != nil {
		steps = t.rec.StepStats()
	}
	if len(steps) == 0 {
		return leftOfFiles(running, transferring, stats)
	}
	for _, s := range steps {
		var mine []operations.Item
		running = slices.DeleteFunc(slices.Clone(running), func(it operations.Item) bool {
			if it.Step == s.Step {
				mine = append(mine, it)
			}
			return it.Step == s.Step
		})
		if !s.Ended {
			left += leftOfFiles(mine, inProgress(s.StatsInfo), s)
		}
	}
	return left + leftOfFiles(running, inProgress(t.own), t.own)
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
