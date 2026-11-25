//go:build postgres_integration

package storage

import "testing"

// TestPostgresRetentionSkipsRunsWithoutCompleteArchive is
// TestRetentionSkipsRunsWithoutCompleteArchive on PostgreSQL.
func TestPostgresRetentionSkipsRunsWithoutCompleteArchive(t *testing.T) {
	store, _ := managementPostgresFixture(t)
	exerciseIntervalRowRetention(t, store.SQLiteStore)
}
