//go:build windows

package main

import "golang.org/x/sys/windows"

// reportFileIsTerminal says the handle is a console: only a console has a
// console mode. NUL and a console both stat as character devices with no
// file ids, so a stat comparison cannot tell them apart.
func reportFileIsTerminal(fd uintptr) bool {
	var mode uint32
	return windows.GetConsoleMode(windows.Handle(fd), &mode) == nil
}
