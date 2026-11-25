//go:build postgres_integration

package api

import "testing"

func TestTerminalSummaryEqualsInProcessCompactionPostgres(t *testing.T) {
	exerciseTerminalSummaryEqualsInProcessCompaction(t, openSetBasedBootPostgres)
}

func TestBootUsesTerminalSummaryWithoutHistoryQueryPostgres(t *testing.T) {
	exerciseBootUsesTerminalSummaryWithoutHistoryQuery(t, openSetBasedBootPostgres)
}
