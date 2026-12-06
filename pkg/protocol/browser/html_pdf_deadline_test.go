package browser

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

// TestRunWithDeadlineAbortsAHungPrint: a print that does not return within
// the timeout is aborted (the abort makes it return) and reported as a
// timeout; a print that returns in time is passed through untouched.
func TestRunWithDeadlineAbortsAHungPrint(t *testing.T) {
	release := make(chan struct{})
	var aborted atomic.Bool
	start := time.Now()
	out, err := runWithDeadline(50*time.Millisecond, func() ([]byte, error) {
		<-release
		return []byte("late"), nil
	}, func() {
		aborted.Store(true)
		close(release)
	})
	if !errors.Is(err, errHTMLPDFPrintTimeout) || out != nil || !aborted.Load() {
		t.Fatalf("out=%q err=%v aborted=%v", out, err, aborted.Load())
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("returned after %s", elapsed)
	}

	out, err = runWithDeadline(time.Second, func() ([]byte, error) { return []byte("%PDF"), nil }, func() { t.Fatal("aborted a print that finished") })
	if err != nil || string(out) != "%PDF" {
		t.Fatalf("out=%q err=%v", out, err)
	}
	boom := errors.New("boom")
	if _, err := runWithDeadline(time.Second, func() ([]byte, error) { return nil, boom }, func() {}); !errors.Is(err, boom) {
		t.Fatalf("err=%v", err)
	}
}
