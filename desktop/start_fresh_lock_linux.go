//go:build linux

package main

import (
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

// Inode flags (chattr) that forbid a move.
const (
	fsImmutableFlag = 0x10 // FS_IMMUTABLE_FL, chattr +i
	fsAppendFlag    = 0x20 // FS_APPEND_FL, chattr +a
)

// fileLockAdvice says how to clear the chattr flags on path that forbid a
// move (neither a link nor a rename can take such a file), naming the flag
// actually set; "" when none is, or they cannot be read.
func fileLockAdvice(path string, _ os.FileInfo) string {
	file, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer file.Close()
	flags, err := unix.IoctlGetUint32(int(file.Fd()), unix.FS_IOC_GETFLAGS)
	if err != nil {
		return ""
	}
	var steps []string
	if flags&fsImmutableFlag != 0 {
		steps = append(steps, "it is immutable (chattr +i): an administrator can clear it with chattr -i")
	}
	if flags&fsAppendFlag != 0 {
		steps = append(steps, "it is append-only (chattr +a): an administrator can clear it with chattr -a")
	}
	return strings.Join(steps, "; ")
}
