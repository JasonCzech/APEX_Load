//go:build unix

package storage

import (
	"fmt"

	"golang.org/x/sys/unix"
)

// sqliteFileChangeStamp is the file's device, inode and change time (ctime
// moves on every write and rename, unlike an mtime a program can set back);
// "" when it cannot be read.
func sqliteFileChangeStamp(path string) string {
	var stat unix.Stat_t
	if err := unix.Stat(path, &stat); err != nil {
		return ""
	}
	return fmt.Sprintf("%v:%v:%v.%v", stat.Dev, stat.Ino, stat.Ctim.Sec, stat.Ctim.Nsec)
}
