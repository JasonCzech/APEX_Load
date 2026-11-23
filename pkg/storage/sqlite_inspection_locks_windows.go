//go:build windows

package storage

import (
	"errors"
	"os"
)

// sqliteLockHeldElsewhere: SQLite's Windows locks are not read here; the
// inspection relies on its files' sizes and modification times.
func sqliteLockHeldElsewhere(string) bool { return false }

// holdSQLiteInspectionOwner creates the owner file and keeps it open until
// release: Windows refuses to remove a file another handle has open.
func holdSQLiteInspectionOwner(path string) (func(), error) {
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	return func() { _ = file.Close() }, nil
}

// claimSQLiteInspectionOwner removes the owner file, which succeeds only
// when no start has it open (its start stopped).
func claimSQLiteInspectionOwner(path string) bool {
	err := os.Remove(path)
	return err == nil || errors.Is(err, os.ErrNotExist)
}
