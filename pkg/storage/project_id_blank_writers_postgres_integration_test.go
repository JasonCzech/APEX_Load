//go:build postgres_integration

package storage

import "testing"

// The WP4.1 blank-project writer check on PostgreSQL (project_id_blank_writers_test.go).

func TestPostgresBlankProjectWritersStoreTheDefaultProject(t *testing.T) {
	store, _ := newPostgresTestStore(t, "blank_project_writers")
	checkBlankProjectWritersStoreTheDefaultProject(t, store.SQLiteStore)
}
