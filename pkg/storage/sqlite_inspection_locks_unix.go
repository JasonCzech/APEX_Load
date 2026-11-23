//go:build unix

package storage

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// SQLite's Unix VFS takes POSIX record locks. Only the locks a writer holds
// are evidence that a process is changing the database: in WAL mode the
// -shm's WRITE (offset 120) and CHECKPOINT (121) lock bytes, in a rollback
// journal mode the database file's PENDING (1 GiB) and RESERVED (the byte
// after) bytes. An idle connection also holds the -shm's DMS byte (128) or
// read marks (123 to 127), or a SHARED lock on the database file; those are
// never counted, so a damaged database another process merely has open is
// refused as corrupt at once.
const (
	sqliteShmWriteLockOffset = 120
	sqliteShmWriteLockBytes  = 2 // WRITE and CHECKPOINT
	sqlitePendingByte        = 0x40000000
	sqliteWriteLockBytes     = 2 // PENDING and RESERVED
	sqliteNoOtherLockers     = unix.F_UNLCK
)

// sqliteLockHeldElsewhere reports whether another process holds a SQLite
// writer's lock on the database. F_GETLK does not report this process's own
// locks. Opening and closing a descriptor drops every POSIX lock this
// process holds on the file, a connection's included, so it is called only
// while this process has no connection to the database (the preflight runs
// before the store opens it).
func sqliteLockHeldElsewhere(path string) bool {
	return sqliteRangeLocked(path+"-shm", sqliteShmWriteLockOffset, sqliteShmWriteLockBytes) ||
		sqliteRangeLocked(path, sqlitePendingByte, sqliteWriteLockBytes)
}

func sqliteRangeLocked(path string, start, length int64) bool {
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer file.Close()
	lock := unix.Flock_t{Type: unix.F_WRLCK, Whence: 0, Start: start, Len: length}
	if err := unix.FcntlFlock(file.Fd(), unix.F_GETLK, &lock); err != nil {
		return false
	}
	return lock.Type != sqliteNoOtherLockers
}

// holdSQLiteInspectionOwner creates the owner file and holds an exclusive
// flock on it until release.
func holdSQLiteInspectionOwner(path string) (func(), error) {
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = file.Close()
		return nil, err
	}
	return func() { _ = file.Close() }, nil
}

// claimSQLiteInspectionOwner reports whether no start holds the owner file
// (its start stopped): the directory may then be removed.
func claimSQLiteInspectionOwner(path string) bool {
	file, err := os.Open(path)
	if err != nil {
		return errors.Is(err, os.ErrNotExist)
	}
	defer file.Close()
	return unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB) == nil
}
