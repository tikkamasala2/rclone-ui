package agents

import (
	"testing"

	"github.com/rclone/rclone-ui/core/operations"
	"github.com/rclone/rclone-ui/core/transfers"
)

// Three folders of the same names, moved at once: rclone counted 3 transfers of 12 files.
func TestFilesTransferredOfAMove(t *testing.T) {
	stats := &transfers.Summary{Transfers: 3, Renames: 12}
	for _, c := range []struct {
		operation operations.Operation
		sources   int
		want      int64
	}{
		{operations.OperationMove, 4, 12},
		{operations.OperationMove, 1, 3},
		{operations.OperationSync, 4, 3},
	} {
		got := filesTransferred(transfers.Transfer{Operation: c.operation, Sources: make([]string, c.sources), Stats: stats})
		if got != c.want {
			t.Errorf("%s of %d sources: %d files, want %d", c.operation, c.sources, got, c.want)
		}
	}
}
