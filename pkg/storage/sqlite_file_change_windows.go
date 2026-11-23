//go:build windows

package storage

import (
	"fmt"

	"golang.org/x/sys/windows"
)

// sqliteFileChangeStamp is the file's volume serial number and file index,
// read through an open handle when the stamp is taken. (os.SameFile on
// Windows loads them lazily, from the path, when it first compares: a stamp
// taken before a file was deleted and re-created would read the new file's
// identity.) "" when it cannot be read.
func sqliteFileChangeStamp(path string) string {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return ""
	}
	handle, err := windows.CreateFile(name, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(handle)
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &info); err != nil {
		return ""
	}
	return fmt.Sprintf("%x:%x:%x", info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow)
}
