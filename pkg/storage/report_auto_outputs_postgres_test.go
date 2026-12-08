//go:build postgres_integration

package storage

import "testing"

// The run-end report queue runs as written on PostgreSQL, each test in a
// schema of its own (newPostgresTestStore).

func TestPostgresReportAutoOutputEnqueuedAtArchiveCommit(t *testing.T) {
	store, _ := newPostgresTestStore(t, "report_auto_outputs_enqueue")
	exerciseReportAutoOutputEnqueuedAtArchiveCommit(t, store.SQLiteStore)
}

func TestPostgresReportAutoOutputReEnqueueIsIdempotent(t *testing.T) {
	store, _ := newPostgresTestStore(t, "report_auto_outputs_idempotent")
	exerciseReportAutoOutputReEnqueueIsIdempotent(t, store.SQLiteStore)
}

func TestPostgresReportAutoOutputRetriesAreBounded(t *testing.T) {
	store, _ := newPostgresTestStore(t, "report_auto_outputs_retries")
	exerciseReportAutoOutputRetriesAreBounded(t, store.SQLiteStore)
}

func TestPostgresReportAutoOutputDeferAndRefresh(t *testing.T) {
	store, _ := newPostgresTestStore(t, "report_auto_outputs_defer")
	exerciseReportAutoOutputDeferAndRefresh(t, store.SQLiteStore)
}

func TestPostgresReportAutoOutputDeferralIsBounded(t *testing.T) {
	store, _ := newPostgresTestStore(t, "report_auto_outputs_bounded")
	exerciseReportAutoOutputDeferralIsBounded(t, store.SQLiteStore)
}

func TestPostgresReportAutoOutputsDeletedWithRun(t *testing.T) {
	store, _ := newPostgresTestStore(t, "report_auto_outputs_run_delete")
	exerciseReportAutoOutputsDeletedWithRun(t, store.SQLiteStore)
}

func TestPostgresReportAutoOutputBoundNeedsPriorDeferral(t *testing.T) {
	store, _ := newPostgresTestStore(t, "report_auto_outputs_prior_deferral")
	exerciseReportAutoOutputBoundNeedsPriorDeferral(t, store.SQLiteStore)
}

func TestPostgresReportAutoOutputRequeueClaim(t *testing.T) {
	store, _ := newPostgresTestStore(t, "report_auto_outputs_requeue")
	exerciseReportAutoOutputRequeueClaim(t, store.SQLiteStore)
}
