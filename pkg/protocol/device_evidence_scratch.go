package protocol

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// DeviceEvidenceScratchPattern names a session's device evidence scratch
// directory (os.MkdirTemp under the system temp directory).
const DeviceEvidenceScratchPattern = "apexload-device-evidence-*"

// DeviceEvidenceScratchStaleAfter is how long a scratch directory may go
// untouched before a starting generator or controller takes it for one a
// process that ended left behind. A live session touches its own more often
// (DeviceEvidenceScratchTouchEvery).
const DeviceEvidenceScratchStaleAfter = time.Hour

// DeviceEvidenceScratchTouchEvery is how often a live session refreshes its
// scratch directory's time, so another process's sweep never takes it.
const DeviceEvidenceScratchTouchEvery = 10 * time.Minute

// ReclaimStaleDeviceEvidenceScratch removes device evidence scratch
// directories under dir (the system temp directory when empty) untouched
// for olderThan: a generator or controller that stopped mid-session left
// them. Links and
// files are never followed or removed. It returns how many it removed.
func ReclaimStaleDeviceEvidenceScratch(ctx context.Context, dir string, olderThan time.Duration) (int, error) {
	if dir == "" {
		dir = os.TempDir()
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, err
	}
	prefix := strings.TrimSuffix(DeviceEvidenceScratchPattern, "*")
	reclaimed := 0
	var errs []error
	for _, entry := range entries {
		if ctx.Err() != nil {
			return reclaimed, errors.Join(append(errs, ctx.Err())...)
		}
		if !strings.HasPrefix(entry.Name(), prefix) || !entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		info, err := entry.Info()
		if err != nil || time.Since(info.ModTime()) <= olderThan {
			continue
		}
		if err := os.RemoveAll(filepath.Join(dir, entry.Name())); err != nil {
			errs = append(errs, err)
			continue
		}
		reclaimed++
	}
	return reclaimed, errors.Join(errs...)
}
