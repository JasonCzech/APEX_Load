//go:build !(darwin || dragonfly || freebsd || netbsd || openbsd || aix || linux || solaris || zos || windows)

package main

// reportFileIsTerminal cannot ask the platform; binary output is written.
func reportFileIsTerminal(uintptr) bool {
	return false
}
