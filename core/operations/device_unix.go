//go:build unix

package operations

import (
	"io/fs"
	"syscall"
)

// sameDevice reports whether another folder is on the file system of the one that info describes.
func sameDevice(info fs.FileInfo) func(fs.FileInfo) bool {
	device := func(i fs.FileInfo) any {
		if st, ok := i.Sys().(*syscall.Stat_t); ok {
			return st.Dev
		}
		return nil
	}
	of := device(info)
	return func(other fs.FileInfo) bool { return device(other) == of }
}
