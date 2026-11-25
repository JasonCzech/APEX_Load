package storage

import "testing"

// TestReviewAUAPostSealColumnChecklistKeepsTheSeal (audit proof, Auditor A).
//
// AGENTS.md "Schema Changes" tells the author of a post-seal migration to
// update, "in the same change", the authored-column lists the
// content-revision triggers watch (scriptAuthoredColumns,
// scenarioAuthoredColumns). TestRunChangeTrackedColumnsCoverTests likewise
// forces every new tests column into runChangeTrackedColumns or
// runChangeIgnoredColumns. This test follows that checklist for one new
// column per list and expects the sealed baseline fingerprint to survive, as
// a documented, supported step must. It fails: each list is an input of the
// sealed baseline's trigger and function text, so the documented step breaks
// TestBaselineFingerprintIsFrozen (and, shipped, would make every installed
// database refuse to start with fingerprint_mismatch).
func TestReviewAUAPostSealColumnChecklistKeepsTheSeal(t *testing.T) {
	lists := []struct {
		name string
		list *[]string
	}{
		{"scriptAuthoredColumns", &scriptAuthoredColumns},
		{"scenarioAuthoredColumns", &scenarioAuthoredColumns},
		{"runChangeTrackedColumns", &runChangeTrackedColumns},
	}
	for _, entry := range lists {
		saved := *entry.list
		*entry.list = append(append([]string(nil), saved...), "review_aua_new_column")
		for _, dialect := range []storeDialect{storeDialectSQLite, storeDialectPostgres} {
			if got := computeBaselineFingerprint(dialect); got != sealedBaselineFingerprints[dialect] {
				t.Errorf("adding one column to %s changes the sealed %s baseline fingerprint (%s -> %s): the AGENTS.md post-seal step cannot be followed",
					entry.name, dialect, sealedBaselineFingerprints[dialect][:12], got[:12])
			}
		}
		*entry.list = saved
	}
	// runChangeIgnoredColumns is the only classification the seal leaves open
	// for a new tests column: HA followers then never learn of its changes
	// through the run change log.
	saved := runChangeIgnoredColumns
	runChangeIgnoredColumns = append(append([]string(nil), saved...), "review_aua_new_column")
	for _, dialect := range []storeDialect{storeDialectSQLite, storeDialectPostgres} {
		if got := computeBaselineFingerprint(dialect); got != sealedBaselineFingerprints[dialect] {
			t.Errorf("runChangeIgnoredColumns also feeds the %s fingerprint", dialect)
		} else {
			t.Logf("%s: only runChangeIgnoredColumns keeps the seal for a new tests column", dialect)
		}
	}
	runChangeIgnoredColumns = saved
}
