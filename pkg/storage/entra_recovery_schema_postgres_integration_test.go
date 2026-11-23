//go:build postgres_integration

package storage

import (
	"context"
	"testing"
)

// The offline Entra recovery store makes the controller's own start
// decision first: a search_path whose first schema is missing (PostgreSQL
// would resolve names in the next one) is refused, as the controller
// refuses it, and the recovery writes nothing into the other schema.
func TestPostgresEntraRecoveryRefusesAMissingFirstSchema(t *testing.T) {
	admin, databaseURL := baselinePostgresAdmin(t)
	other := pgEdgeSchemaNamed(t, admin, "recovery_other")
	store := openPostgresBootStore(t, postgresURLWithSearchPath(t, databaseURL, other))
	closePostgresStore(t, store)

	missing := "edge_recovery_missing_first"
	if _, err := admin.Exec(`DROP SCHEMA IF EXISTS ` + quotePostgresIdentifier(missing) + ` CASCADE`); err != nil {
		t.Fatal(err)
	}
	misnamed := postgresURLWithSearchPath(t, databaseURL, missing+","+other)
	if store, err := NewPostgresStore(misnamed, StoreConnectionOptions{}, false); err == nil {
		_ = store.Close()
		t.Fatal("setup: the controller opened a search_path whose first schema is missing")
	}
	recovery, err := OpenEntraRecoveryStore(context.Background(), StoreConfig{Backend: StoreBackendPostgres, DatabaseURL: misnamed})
	if err == nil {
		var schema string
		_ = recovery.db.QueryRow(`SELECT current_schema()`).Scan(&schema)
		_ = recovery.Close()
		t.Fatalf("Entra recovery opened search_path %s,%s and would write into schema %q", missing, other, schema)
	}
	// The baseline schema itself still opens for recovery.
	good, err := OpenEntraRecoveryStore(context.Background(), StoreConfig{Backend: StoreBackendPostgres, DatabaseURL: postgresURLWithSearchPath(t, databaseURL, other)})
	if err != nil {
		t.Fatalf("recovery of the baseline schema: %v", err)
	}
	_ = good.Close()
}
