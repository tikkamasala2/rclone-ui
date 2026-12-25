//go:build !unix

package operations

import "io/fs"

// rclone's one_file_system does nothing here either.
func sameDevice(fs.FileInfo) func(fs.FileInfo) bool { return nil }
