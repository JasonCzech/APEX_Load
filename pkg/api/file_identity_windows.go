//go:build windows

package api

import (
	"os"

	"github.com/jasonczech/apexload/pkg/internal/winfs"
)

// lstatIdentity is os.Lstat with the identity of the object the path names
// now. On Windows os.Lstat reads the volume and file index only at the first
// os.SameFile, from whatever the path names by then, so a recorded identity
// would match a later replacement; winfs.Lstat reads them through one handle.
func lstatIdentity(path string) (os.FileInfo, error) {
	return winfs.Lstat(path)
}

// recordFileIdentity makes info, from os.Stat or os.Lstat, carry the identity
// of the file it described now, for comparison after the file may have been
// replaced. Without this, Windows reads the identity at the first
// os.SameFile. If it cannot be read, comparisons with info report a change.
func recordFileIdentity(info os.FileInfo) os.FileInfo {
	if info != nil {
		_ = os.SameFile(info, info)
	}
	return info
}
