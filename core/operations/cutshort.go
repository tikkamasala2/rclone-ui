package operations

import (
	"context"
	"sync/atomic"

	"github.com/rclone/rclone/fs"

	"github.com/rclone/rclone-ui/core/logs/rclonelog"
)

// cutShort returns err, or else why ctx has ended. rclone's copy, move, sync and bisync of a folder
// return no error when they are stopped while no file is being copied, such as during a listing
// (processError in fs/sync/sync.go ignores a plain cancel). Without this, a folder that was hardly
// looked at would count as done, and a retry or a resume would leave it out.
//
// It is for these only, and right after them. A single file's copy or move does return an error
// unless the file is through, and taking a finished move for a stopped one makes its retry fail,
// because the source is gone.
func cutShort(ctx context.Context, err error) error {
	if err == nil {
		return ctx.Err()
	}
	return err
}

// dirMoved is what rclone's MoveDir logs once the remote has moved the folder in one go. A stop
// that comes after that changes nothing: the source is gone, and the move is done. If a later
// version of rclone words it otherwise, such a move is taken for stopped, and
// TestAFinishedRenameStaysDone fails.
const dirMoved = "Server side directory move succeeded"

// moveWhole is rclone's MoveDir, which returns an error too when it was stopped before its end.
// A move file by file that ends as the stop comes counts as stopped. Where its emptied source
// folder is still there, running it again finds nothing to move, and succeeds. A bucket has no
// empty folders, so there the second run fails: the source can't be found.
func moveWhole(ctx context.Context, dst, src fs.Fs, deleteEmptySrcDirs, createEmptySrcDirs bool) error {
	var moved atomic.Bool
	heard := rclonelog.Listen(ctx, func(msg string) {
		if msg == dirMoved {
			moved.Store(true)
		}
	})
	err := moveDir(heard, dst, src, deleteEmptySrcDirs, createEmptySrcDirs)
	if moved.Load() {
		return err
	}
	return cutShort(ctx, err)
}
