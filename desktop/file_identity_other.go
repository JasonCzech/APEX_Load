//go:build !unix && !windows

package main

// databaseFileIdentity: no file identity here; a moving record then relies
// on its "moved" rewrite alone.
func databaseFileIdentity(string) string { return "" }

// differentDatabaseFile: nothing to compare here.
func differentDatabaseFile(string, string) bool { return false }

// sameDatabaseFile: nothing to compare here (the size and modification
// time decide).
func sameDatabaseFile(string, string) bool { return false }
