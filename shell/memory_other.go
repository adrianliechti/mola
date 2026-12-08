//go:build !linux && !darwin && !windows

package shell

// hostMemory is the host's physical memory in bytes, or 0 if not known.
func hostMemory() int64 { return 0 }
