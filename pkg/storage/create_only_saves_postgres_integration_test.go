//go:build postgres_integration

package storage

import "testing"

func TestPostgresCreateReusableBlockAndCollectorRefuseTakenIDs(t *testing.T) {
	store := openRaceStore(t, "wp410_create_only")
	exerciseCreateOnlyBlockAndCollector(t, store.SQLiteStore)
}
