//go:build !windows

package api

import "os"

// lstatIdentity is os.Lstat; outside Windows its identity (device and inode)
// is read at the call. See file_identity_windows.go.
func lstatIdentity(path string) (os.FileInfo, error) {
	return os.Lstat(path)
}

// recordFileIdentity returns info; outside Windows its identity is already
// read. See file_identity_windows.go.
func recordFileIdentity(info os.FileInfo) os.FileInfo {
	return info
}
