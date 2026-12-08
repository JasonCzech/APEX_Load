//go:build aix || linux || solaris || zos

package main

import "golang.org/x/sys/unix"

// reportFileIsTerminal says the descriptor is a terminal: it has terminal
// attributes (the null device and other character devices do not).
func reportFileIsTerminal(fd uintptr) bool {
	_, err := unix.IoctlGetTermios(int(fd), unix.TCGETS)
	return err == nil
}
