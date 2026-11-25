package storage

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestReviewAUCRetentionPlans shows the plans of the two list statements of
// interval-row retention (WP5.7): every pass reads all of tests.
func TestReviewAUCRetentionPlans(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "auc.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	eligible, args := intervalRowRetentionEligible("t")
	candidates := `SELECT t.id FROM tests t JOIN run_archives ra ON ra.test_id = t.id
		WHERE ` + eligible + ` AND ` + intervalRowsPresent("t") + `
		ORDER BY ra.completed_at ASC, t.id ASC LIMIT ?`
	candidateArgs := append(append([]any{}, args...), time.Now().UTC(), 10)
	// The eligibility predicate binds the cutoff inside; order of args as the store builds them.
	stamped := `SELECT t.id FROM tests t
		WHERE t.interval_rows_pruned_at IS NOT NULL AND ` + intervalRowsPresent("t") + `
		ORDER BY t.interval_rows_pruned_at ASC, t.id ASC LIMIT ?`
	for name, q := range map[string]struct {
		query string
		args  []any
	}{"stamped": {stamped, []any{10}}, "candidates": {candidates, candidateArgs}} {
		plan, err := explainStorageQuery(store, q.query, q.args)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		t.Logf("%s plan:\n%s", name, plan.text)
		if strings.Contains(plan.text, "SCAN t") && name == "stamped" {
			t.Errorf("%s: the statement scans every tests row on each retention pass (no index leads on interval_rows_pruned_at)", name)
		}
	}
}
