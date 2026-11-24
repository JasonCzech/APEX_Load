//go:build postgres_integration

package storage

import "testing"

func TestServiceAccountGrantsRoundTripAsRowsPostgres(t *testing.T) {
	store, _ := newPostgresTestStore(t, "sa_grants")
	testServiceAccountGrantsRoundTripAsRows(t, store.SQLiteStore)
}

func TestProjectDeleteRemovesServiceAccountBindingsPostgres(t *testing.T) {
	store, _ := newPostgresTestStore(t, "sa_project_delete")
	testProjectDeleteRemovesServiceAccountBindings(t, store.SQLiteStore)
}

func TestDomainDeleteRemovesServiceAccountBindingsPostgres(t *testing.T) {
	store, _ := newPostgresTestStore(t, "sa_domain_delete")
	testDomainDeleteRemovesServiceAccountBindings(t, store.SQLiteStore)
}
