//go:build darwin || freebsd || netbsd || openbsd || dragonfly

package main

import (
	"os"
	"strings"
	"syscall"
)

// File flags that forbid a move: immutable or append-only, set by the
// owner (UF_*; Finder's Locked is UF_IMMUTABLE) or by the system (SF_*).
const (
	ufImmutable = 0x2
	ufAppend    = 0x4
	sfImmutable = 0x20000
	sfAppend    = 0x40000
)

// fileLockAdvice says how to clear the flags on info that forbid a move
// (neither a link nor a rename can take such a file), naming the flag
// actually set; "" when none is.
func fileLockAdvice(_ string, info os.FileInfo) string {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return ""
	}
	flags := stat.Flags
	var steps []string
	if flags&ufImmutable != 0 {
		steps = append(steps, "it is locked: in the Finder, Get Info and clear Locked, or run chflags nouchg on it")
	}
	if flags&ufAppend != 0 {
		steps = append(steps, "it is append-only: run chflags nouappnd on it")
	}
	if flags&(sfImmutable|sfAppend) != 0 {
		steps = append(steps, "it has a system immutable or append-only flag (schg, sappnd): only an administrator can clear it (chflags noschg, nosappnd), and on macOS only from Recovery")
	}
	return strings.Join(steps, "; ")
}
