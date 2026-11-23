//go:build windows

package main

import (
	"fmt"
	"strings"

	"golang.org/x/sys/windows"
)

// databaseFileIdentity is the file's volume serial number and file index,
// read through an open handle: the same under every name the file takes (a
// link or rename keeps it), different for another file. "" when it cannot
// be read.
func databaseFileIdentity(path string) string {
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

// differentDatabaseFile reports whether current names, beyond doubt, a
// different file than recorded did, both read in the database's own folder
// (so on one volume). Only the file index counts: the folder fixes the
// volume, and its serial number is not needed to tell two files on it
// apart. Anything that cannot be compared is not a difference.
func differentDatabaseFile(recorded, current string) bool {
	recordedIndex, currentIndex := identityFileIndex(recorded), identityFileIndex(current)
	return recordedIndex != "" && currentIndex != "" && recordedIndex != currentIndex
}

// sameDatabaseFile reports whether current names, beyond doubt, the file
// recorded did: the same file index, both read in the database's own
// folder.
func sameDatabaseFile(recorded, current string) bool {
	recordedIndex, currentIndex := identityFileIndex(recorded), identityFileIndex(current)
	return recordedIndex != "" && recordedIndex == currentIndex
}

func identityFileIndex(identity string) string {
	if _, rest, ok := strings.Cut(identity, ":"); ok && strings.Contains(rest, ":") {
		return rest
	}
	return ""
}
