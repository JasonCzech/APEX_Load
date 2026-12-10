//go:build !windows

package api

// isPlatformProcessResourceError reports whether err is a platform-native
// error for an exhausted process resource beyond the POSIX errno values
// markArchiveLocalReadError checks; there are none outside Windows.
func isPlatformProcessResourceError(error) bool { return false }
