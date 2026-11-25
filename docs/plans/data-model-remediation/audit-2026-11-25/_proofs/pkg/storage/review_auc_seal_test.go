package storage

import "testing"

// TestReviewAUCTrackedColumnListsAreSealedBaselineInput: AGENTS.md tells the
// author of a migration that adds an authored column to add it to
// scriptAuthoredColumns / scenarioAuthoredColumns, and
// TestRunChangeTrackedColumnsCoverTests makes a new tests column join
// runChangeTrackedColumns or runChangeIgnoredColumns. Each of those lists
// feeds the sealed baseline fingerprint, so following either instruction
// changes the version-100 fingerprint (every installed database is then
// refused, fingerprint_mismatch).
func TestReviewAUCTrackedColumnListsAreSealedBaselineInput(t *testing.T) {
	for name, list := range map[string]*[]string{
		"runChangeTrackedColumns": &runChangeTrackedColumns,
		"scriptAuthoredColumns":   &scriptAuthoredColumns,
		"scenarioAuthoredColumns": &scenarioAuthoredColumns,
	} {
		saved := *list
		*list = append(append([]string(nil), saved...), "added_by_migration_101")
		for _, dialect := range []storeDialect{storeDialectSQLite, storeDialectPostgres} {
			sealed := sealedSQLiteBaselineFingerprint
			if dialect == storeDialectPostgres {
				sealed = sealedPostgresBaselineFingerprint
			}
			if got := computeBaselineFingerprint(dialect); got != sealed {
				t.Errorf("%s: adding a column to %s changes the sealed baseline fingerprint (%s -> %s)", dialect, name, sealed[:12], got[:12])
			}
		}
		*list = saved
	}
}
