//go:build postgres_integration

package storage

import "testing"

// TestPostgresTerminalSummaryWrittenOnceAtTerminalTransition is
// TestTerminalSummaryWrittenOnceAtTerminalTransition on PostgreSQL.
func TestPostgresTerminalSummaryWrittenOnceAtTerminalTransition(t *testing.T) {
	store, _ := managementPostgresFixture(t)
	exerciseTerminalSummaryWrittenOnce(t, store.SQLiteStore)
}
