package catalog

import (
	"encoding/json"
	"strconv"
	"sync/atomic"
)

// DefaultTransfers is how many files a transfer handles at once unless the user chose otherwise.
const DefaultTransfers = 8

var filesAtOnce atomic.Int64

// SetTransfers sets the app's default for --transfers of the transfers started from now on, and
// 0 for DefaultTransfers. Mounts and serves keep DefaultTransfers.
func SetTransfers(n int) { filesAtOnce.Store(int64(n)) }

func configDefaults(transfers int) Group {
	return Group{
		"transfers": json.RawMessage(strconv.Itoa(transfers)),
		"checkers":  json.RawMessage(`16`),
	}
}

func multiThreadDefaults() Group {
	return Group{
		"multi_thread_streams": json.RawMessage(`8`),
	}
}

// With rclone's own default (off), most apps can open the files on a mount but can't save them.
func mountVFSDefaults() Group {
	return Group{
		"vfs_cache_mode": json.RawMessage(`"writes"`),
	}
}

// Defaults returns the app's default options, keyed by operation ("copy", "mount"…) and then by
// the form's group ("config", "copy"…). An operation without defaults is left out. Each call
// returns new maps, so a caller may change them.
func Defaults() map[string]map[string]Group {
	transfers := int(filesAtOnce.Load())
	if transfers <= 0 {
		transfers = DefaultTransfers
	}
	withMultiThread := func(own string) map[string]Group {
		return map[string]Group{own: multiThreadDefaults(), "config": configDefaults(transfers)}
	}
	save := configDefaults(transfers)
	for name, value := range multiThreadDefaults() {
		save[name] = value
	}
	return map[string]map[string]Group{
		"copy":   withMultiThread("copy"),
		"move":   withMultiThread("move"),
		"sync":   withMultiThread("sync"),
		"bisync": withMultiThread("bisync"),
		"save":   {"config": save},
		"delete": {"config": configDefaults(transfers)},
		"purge":  {"config": configDefaults(transfers)},
		"mount":  {"config": configDefaults(DefaultTransfers), "vfs": mountVFSDefaults()},
		"serve":  {"config": configDefaults(DefaultTransfers)},
	}
}
