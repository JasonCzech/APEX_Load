//go:build !unix && !windows

package storage

// sqliteFileChangeStamp: no identity or change time here; the stamps compare
// size and modification time.
func sqliteFileChangeStamp(string) string { return "" }
