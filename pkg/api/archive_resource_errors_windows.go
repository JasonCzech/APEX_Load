//go:build windows

package api

import (
	"errors"
	"syscall"
)

// Native Windows error codes for an exhausted process resource, which the
// POSIX errno values (EMFILE, ENOMEM, ENOBUFS) do not match on Windows.
const (
	windowsErrorTooManyOpenFiles syscall.Errno = 4     // ERROR_TOO_MANY_OPEN_FILES
	windowsErrorNotEnoughMemory  syscall.Errno = 8     // ERROR_NOT_ENOUGH_MEMORY
	windowsErrorOutOfMemory      syscall.Errno = 14    // ERROR_OUTOFMEMORY
	windowsWSAENOBUFS            syscall.Errno = 10055 // WSAENOBUFS
)

// isPlatformProcessResourceError reports whether err is a native Windows
// error for an exhausted process resource (see markArchiveLocalReadError).
func isPlatformProcessResourceError(err error) bool {
	return errors.Is(err, windowsErrorTooManyOpenFiles) || errors.Is(err, windowsErrorNotEnoughMemory) ||
		errors.Is(err, windowsErrorOutOfMemory) || errors.Is(err, windowsWSAENOBUFS)
}
