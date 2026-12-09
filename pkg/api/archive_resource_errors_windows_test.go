//go:build windows

package api

import (
	"errors"
	"os"
	"testing"
)

// Native Windows resource-exhaustion errors are the controller's, like
// EMFILE and ENOMEM elsewhere: not counted as the archive's failure.
func TestArchiveLocalReadWindowsResourceErrors(t *testing.T) {
	for _, errno := range []error{windowsErrorTooManyOpenFiles, windowsErrorNotEnoughMemory, windowsErrorOutOfMemory, windowsWSAENOBUFS} {
		err := markArchiveLocalReadError(&os.PathError{Op: "open", Path: "transactions.jsonl", Err: errno})
		if errors.Is(err, errRunArchiveFailing) {
			t.Errorf("%v: marked as the archive's failure", errno)
		}
	}
}
