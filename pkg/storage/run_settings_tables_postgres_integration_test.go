//go:build postgres_integration

package storage

import "testing"

// The WP4.3 run-family checks on PostgreSQL (run_settings_tables_test.go).

func TestPostgresRunFamiliesNeverWriteAppSettings(t *testing.T) {
	store, _ := newPostgresTestStore(t, "run_families")
	checkRunFamiliesNeverWriteAppSettings(t, store.SQLiteStore)
}

func TestPostgresReportAnnotationCompareAndSwapPreserved(t *testing.T) {
	store, _ := newPostgresTestStore(t, "report_cas")
	checkReportAnnotationCompareAndSwapPreserved(t, store.SQLiteStore)
}

func TestPostgresNotificationClaimAfterRunDeleteIsRefused(t *testing.T) {
	store, _ := newPostgresTestStore(t, "claim_delete")
	checkNotificationClaimAfterRunDeleteIsRefused(t, store.SQLiteStore)
}

func TestPostgresRCAAdmissionKeysetPaging(t *testing.T) {
	store, _ := newPostgresTestStore(t, "rca_keyset")
	checkRCAAdmissionKeysetPaging(t, store.SQLiteStore)
}

func TestPostgresRunDeleteCascadesReportRows(t *testing.T) {
	store, _ := newPostgresTestStore(t, "report_cascade")
	checkRunDeleteCascadesReportRows(t, store.SQLiteStore)
}
