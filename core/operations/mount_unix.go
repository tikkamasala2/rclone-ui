//go:build unix

package operations

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

func deviceOf(path string) (any, bool) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return nil, false
	}
	return st.Dev, true
}

// mountOf returns where the file system that holds path is mounted, or "" for the root.
func mountOf(path string) string {
	// A destination may not be made yet: the nearest folder above it that is there says.
	dir, err := filepath.EvalSymlinks(path)
	for errors.Is(err, fs.ErrNotExist) && filepath.Dir(path) != path {
		path = filepath.Dir(path)
		dir, err = filepath.EvalSymlinks(path)
	}
	if err != nil || !filepath.IsAbs(dir) {
		return ""
	}
	dev, ok := deviceOf(dir)
	if !ok {
		return ""
	}
	for up := filepath.Dir(dir); up != dir; dir, up = up, filepath.Dir(up) {
		if d, ok := deviceOf(up); !ok || d != dev {
			return dir
		}
	}
	return ""
}

// mounted reports whether something is still mounted at point. "" is always. It is a variable for
// the tests.
var mounted = func(point string) bool {
	if point == "" {
		return true
	}
	here, ok := deviceOf(point)
	up, ok2 := deviceOf(filepath.Dir(point))
	return ok && ok2 && here != up
}
