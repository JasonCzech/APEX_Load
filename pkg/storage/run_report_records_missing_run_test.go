package storage

import (
	"errors"
	"testing"
)

// RunReportStore documents that a write for a run that is not stored returns
// ErrRunReportRunMissing; the compare-and-swap update path reports a plain
// conflict instead, so a save racing a run delete answers 409, not 404.
func TestReportCompareAndSwapForMissingRunIsRunMissing(t *testing.T) {
	s := newHAFencingStore(t)
	rec := RunReportRecord{TestID: "no-such-run", Profile: "executive", PayloadJSON: `{"schema_version":1}`}
	if ok, err := s.CompareAndSwapRunReportAnnotations(rec, `{"schema_version":1,"old":true}`); !errors.Is(err, ErrRunReportRunMissing) {
		t.Fatalf("annotations CAS update for a missing run = %v %v, want ErrRunReportRunMissing", ok, err)
	}
	if ok, err := s.CompareAndSwapRunReportVerdict(rec, `{"schema_version":1,"old":true}`); !errors.Is(err, ErrRunReportRunMissing) {
		t.Fatalf("verdict CAS update for a missing run = %v %v, want ErrRunReportRunMissing", ok, err)
	}
}
