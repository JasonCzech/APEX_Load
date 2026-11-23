//go:build unix

package storage

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A live start's inspection directory (its owner file locked) is kept,
// whatever its owner file's and directory's dates say.
func TestLiveStartIsNeverSwept(t *testing.T) {
	for name, offset := range map[string]time.Duration{"future": 2 * time.Hour, "old": -2 * time.Hour} {
		t.Run(name, func(t *testing.T) {
			parent := t.TempDir()
			dir, release, err := makeSQLiteInspectionDir(parent)
			if err != nil {
				t.Fatal(err)
			}
			defer release()
			when := time.Now().Add(offset)
			owner := filepath.Join(dir, sqliteInspectionOwnerFile)
			if err := os.Chtimes(owner, when, when); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(dir, when, when); err != nil {
				t.Fatal(err)
			}
			sweepSQLiteInspectionDirs(parent)
			sweepSQLiteInspectionDirs(parent)
			if _, err := os.Stat(owner); err != nil {
				t.Fatalf("a live start's directory was swept: %v", err)
			}
		})
	}
}
