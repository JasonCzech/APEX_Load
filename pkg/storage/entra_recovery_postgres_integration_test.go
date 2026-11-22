//go:build postgres_integration

package storage

import "testing"

func TestEntraOfflineRecoveryPostgres(t *testing.T) {
	_, databaseURL := newPostgresTestStore(t, "entra_offline_recovery")
	testEntraOfflineRecovery(t, StoreConfig{Backend: StoreBackendPostgres, DatabaseURL: databaseURL})
}
