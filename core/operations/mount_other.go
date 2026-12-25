//go:build !unix

package operations

// A drive that is removed takes its letter with it, so its sources are missing, and not empty.
func mountOf(string) string { return "" }

var mounted = func(string) bool { return true }
