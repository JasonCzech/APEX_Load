//go:build windows

package storage

import "golang.org/x/sys/windows"

// diskFreeBytes is the space available to this process on the volume
// holding dir; false when it cannot be read.
func diskFreeBytes(dir string) (uint64, bool) {
	path, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return 0, false
	}
	var available, total, free uint64
	if err := windows.GetDiskFreeSpaceEx(path, &available, &total, &free); err != nil {
		return 0, false
	}
	return available, true
}
