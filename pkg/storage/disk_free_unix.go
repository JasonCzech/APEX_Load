//go:build linux || darwin || freebsd || dragonfly

package storage

import "golang.org/x/sys/unix"

// diskFreeBytes is the space available to this process on the file system
// holding dir; false when it cannot be read.
func diskFreeBytes(dir string) (uint64, bool) {
	var stat unix.Statfs_t
	if err := unix.Statfs(dir, &stat); err != nil {
		return 0, false
	}
	return uint64(stat.Bavail) * uint64(stat.Bsize), true //nolint:unconvert // Bavail is int64 on FreeBSD and DragonFly, Bsize is signed on Linux
}
