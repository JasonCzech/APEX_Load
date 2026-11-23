//go:build windows

package storage

import (
	"os"
	"path/filepath"
	"testing"
)

// A -journal deleted and re-created with the same size and mtime between
// two stamps is seen as changed: the stamp records the volume and file index
// when it is taken (os.SameFile alone would read the new file's identity at
// comparison time).
func TestWindowsStampSeesAReCreatedFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "apexload.db")
	for _, suffix := range []string{"", "-journal"} {
		if err := os.WriteFile(path+suffix, make([]byte, 4096), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	info, err := os.Stat(path + "-journal")
	if err != nil {
		t.Fatal(err)
	}
	before := stampSQLiteFilesWith(path, "-journal")
	if err := os.Remove(path + "-journal"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+"-journal", make([]byte, 4096), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path+"-journal", info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if stampSQLiteFilesWith(path, "-journal").equal(before) {
		t.Fatal("a -journal deleted and re-created with the same size and mtime is not seen as changed")
	}
}
