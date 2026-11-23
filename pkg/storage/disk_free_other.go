//go:build !linux && !darwin && !freebsd && !dragonfly && !windows

package storage

// diskFreeBytes cannot read free space on this platform.
func diskFreeBytes(string) (uint64, bool) { return 0, false }
