//go:build postgres_integration

package storage

import "testing"

// TestPostgresCaptureBaselineReference writes the PostgreSQL reference; it runs
// only with -capture-baseline-reference, on the reference commit (see
// schema_baseline_reference_test.go).
func TestPostgresCaptureBaselineReference(t *testing.T) {
	if !*captureBaselineReference {
		t.Skip("run with -capture-baseline-reference on the reference commit")
	}
	store := openPostgresBootStore(t, postgresBootTestURL(t, "baseline_reference"))
	t.Cleanup(func() { _ = store.Close() })
	writeBaselineReference(t, store.SQLiteStore)
}
