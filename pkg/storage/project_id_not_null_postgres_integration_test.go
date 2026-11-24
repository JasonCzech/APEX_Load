//go:build postgres_integration

package storage

import "testing"

// The WP4.1 project_id constraint check on PostgreSQL (project_id_not_null_test.go).

func TestPostgresProjectIDRejectsNullAndEmpty(t *testing.T) {
	store, _ := newPostgresTestStore(t, "project_id_not_null")
	checkProjectIDRejectsNullAndEmpty(t, store.SQLiteStore)
}
