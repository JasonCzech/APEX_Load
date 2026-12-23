//go:build !windows

package api

import (
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Opening a FIFO blocks until a writer appears, which would hang every probe.
func TestCAPathValidationDoesNotOpenFIFO(t *testing.T) {
	dir := t.TempDir()
	fifo := filepath.Join(dir, "ca.crt")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	done := make(chan [2]error, 1)
	go func() {
		_, fileErr := validateCAFile(fifo, maxCAFileBytes)
		done <- [2]error{fileErr, validateCADirectory(dir)}
	}()
	select {
	case errs := <-done:
		if errs[0] == nil || !strings.Contains(errs[0].Error(), "not a regular file") || errs[1] == nil {
			t.Fatalf("errs = %v", errs)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("validation blocked on a FIFO")
	}
}
