package protocol

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A starting generator removes scratch directories a stopped one left
// (untouched past the limit) and keeps fresh ones, other directories and
// links.
func TestReclaimStaleDeviceEvidenceScratch(t *testing.T) {
	root := t.TempDir()
	old := time.Now().Add(-2 * time.Hour)
	mk := func(name string, stamp time.Time) string {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(path, "video-1"), []byte("synthetic"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, stamp, stamp); err != nil {
			t.Fatal(err)
		}
		return path
	}
	stale := mk("apexload-device-evidence-111", old)
	fresh := mk("apexload-device-evidence-222", time.Now())
	other := mk("apexload-other-333", old)
	target := mk("elsewhere", old)
	link := filepath.Join(root, "apexload-device-evidence-444")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	reclaimed, err := ReclaimStaleDeviceEvidenceScratch(context.Background(), root, DeviceEvidenceScratchStaleAfter)
	if err != nil || reclaimed != 1 {
		t.Fatalf("reclaimed %d: %v", reclaimed, err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatal("a stale scratch directory was kept")
	}
	for _, kept := range []string{fresh, other, target, link} {
		if _, err := os.Lstat(kept); err != nil {
			t.Fatalf("%s was removed", filepath.Base(kept))
		}
	}
}
