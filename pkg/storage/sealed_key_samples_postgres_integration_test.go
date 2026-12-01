//go:build postgres_integration

package storage

import "testing"

// The wrapping-key probe's store samples on PostgreSQL: each reads its windows
// through an index (never a sequential scan or a sort of the table, which
// would detoast every row of a large column), and only those windows.
func TestPostgresSealedKeySampleQueriesReadABoundedWindow(t *testing.T) {
	checkSealedKeySampleQueriesReadABoundedWindow(t, newPostgresLiveTableTestStore(t).SQLiteStore)
}

func TestPostgresSealedKeySamplesWalkTheStore(t *testing.T) {
	checkSealedKeySamplesWalkTheStore(t, newPostgresLiveTableTestStore(t).SQLiteStore)
}
