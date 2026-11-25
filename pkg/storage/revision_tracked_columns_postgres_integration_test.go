//go:build postgres_integration

package storage

import "testing"

// TestLockOnlyUpdatesMoveNoRevisionPostgres is TestLockOnlyUpdatesMoveNoRevision
// on PostgreSQL, where the deferred revision functions skip an UPDATE that
// changed no column of its row (audit 2026-11-25 M6).
func TestLockOnlyUpdatesMoveNoRevisionPostgres(t *testing.T) {
	store, _ := newPostgresTestStore(t, "lock_only_revision")
	exerciseLockOnlyUpdatesMoveNoRevision(t, store.SQLiteStore)
}
