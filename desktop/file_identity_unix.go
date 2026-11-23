//go:build unix

package main

import (
	"fmt"
	"strings"

	"golang.org/x/sys/unix"
)

// databaseFileIdentity is the file's device and inode: the same under every
// name the file takes (a link or rename keeps it), different for another
// file. "" when it cannot be read.
func databaseFileIdentity(path string) string {
	var stat unix.Stat_t
	if err := unix.Stat(path, &stat); err != nil {
		return ""
	}
	return fmt.Sprintf("%v:%v", stat.Dev, stat.Ino)
}

// differentDatabaseFile reports whether current names, beyond doubt, a
// different file than recorded did, both read in the database's own folder
// (so on one volume). Only the inode counts: a device number is not stable
// across mounts and reboots on btrfs subvolumes, NFS, ZFS or overlay file
// systems. Anything that cannot be compared is not a difference.
func differentDatabaseFile(recorded, current string) bool {
	recordedInode, currentInode := identityInode(recorded), identityInode(current)
	return recordedInode != "" && currentInode != "" && recordedInode != currentInode
}

// sameDatabaseFile reports whether current names, beyond doubt, the file
// recorded did: the same inode, both read in the database's own folder.
func sameDatabaseFile(recorded, current string) bool {
	recordedInode, currentInode := identityInode(recorded), identityInode(current)
	return recordedInode != "" && recordedInode == currentInode
}

func identityInode(identity string) string {
	return identity[strings.LastIndexByte(identity, ':')+1:]
}
