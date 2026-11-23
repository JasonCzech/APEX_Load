package storage

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/jasonczech/apexload/pkg/internal/winfs"
)

func TestOfflineRecoveryKeyUsesProtectedWindowsACL(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "recovery.key")
	for _, invalid := range []string{path + ":stream", `\\.\NUL`} {
		if file, err := CreateOfflineRecoveryKeyFile(invalid); err == nil {
			_ = file.Close()
			t.Fatal("recovery accepted a stream or device path")
		}
	}
	file, err := CreateOfflineRecoveryKeyFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if err := SyncOfflineRecoveryKeyDirectory(dir); err != nil {
		t.Fatal(err)
	}
	file, err = os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if err := winfs.CheckPrivate(file, true); err != nil {
		t.Fatal(err)
	}
}
