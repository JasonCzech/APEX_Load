//go:build !(darwin || freebsd || netbsd || openbsd || dragonfly || linux)

package main

import "os"

// fileLockAdvice: no file flags here forbid a move (Windows' read-only
// attribute is startFreshFileReadOnly's).
func fileLockAdvice(string, os.FileInfo) string { return "" }
