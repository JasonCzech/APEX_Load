//go:build !unix && !windows

package storage

import (
	"os"
	"time"
)

// sqliteLockHeldElsewhere: no lock probe on this platform; the inspection
// relies on its files' sizes and modification times.
func sqliteLockHeldElsewhere(string) bool { return false }

// holdSQLiteInspectionOwner creates the owner file; this platform has no
// lock to hold, so its age stands in for ownership.
func holdSQLiteInspectionOwner(path string) (func(), error) {
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	_ = file.Close()
	return func() {}, nil
}

// claimSQLiteInspectionOwner treats an owner file older than an hour as its
// stopped start's.
func claimSQLiteInspectionOwner(path string) bool {
	info, err := os.Stat(path)
	return err != nil || time.Since(info.ModTime()) > time.Hour
}
