//go:build postgres_integration

package storage

import "testing"

func TestPostgresScriptDebugRunsContract(t *testing.T) {
	store, _ := newPostgresTestStore(t, "script_debug_runs")
	checkScriptDebugRunsContract(t, store.SQLiteStore)
}
