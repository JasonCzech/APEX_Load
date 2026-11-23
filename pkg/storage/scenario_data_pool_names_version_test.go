package storage

import (
	"path/filepath"
	"testing"
	"time"
)

func TestScenarioDataPoolNamesVersionTracksBoundPoolNames(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	exerciseScenarioDataPoolNamesVersion(t, store)
}

// exerciseScenarioDataPoolNamesVersion pins what the scenario HA read refresh
// relies on: the value changes on every rename of a bound pool, including a
// rename back to an earlier name, and stays put for edits the scenario cache
// does not show (pool rows, unbound pools).
func exerciseScenarioDataPoolNamesVersion(t *testing.T, store *SQLiteStore) {
	t.Helper()
	now := time.Now().UTC()
	for _, pool := range []*SharedDataPool{
		{ID: "names-bound", Name: "Customers", ProjectID: DefaultProjectID, CreatedAt: now},
		{ID: "names-unbound", Name: "Spare", ProjectID: DefaultProjectID, CreatedAt: now},
	} {
		if err := store.SaveDataPool(pool); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.SaveScenario(&Scenario{ID: "names-scenario", Name: "Peak", Duration: "1m", CreatedAt: now, UpdatedAt: now}, nil); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveScenarioDataPoolBindings("names-scenario", []ScenarioDataPoolBinding{{
		ID: "names-binding", ScenarioID: "names-scenario", PoolID: "names-bound",
		Alias: "customers", AccessMode: "read_only", SelectionStrategy: "sequential",
	}}); err != nil {
		t.Fatal(err)
	}
	version := func(label string) string {
		t.Helper()
		value, err := store.ScenarioDataPoolNamesVersion()
		if err != nil {
			t.Fatalf("%s: %v", label, err)
		}
		return value
	}
	rename := func(id, name string) {
		t.Helper()
		pool, err := store.GetDataPool(id)
		if err != nil {
			t.Fatal(err)
		}
		expected := pool.UpdatedAt
		pool.Name = name
		if updated, err := store.UpdateDataPoolIfUnchanged(pool, expected); err != nil || !updated {
			t.Fatalf("rename %s to %s: updated=%v err=%v", id, name, updated, err)
		}
	}

	original := version("bound")
	if again := version("repeat"); again != original {
		t.Fatalf("version is not stable without writes: %q then %q", original, again)
	}
	if err := store.SaveDataPoolRow(&SharedDataPoolRow{ID: "names-row", PoolID: "names-bound", Data: map[string]string{"email": "a@example.test"}}); err != nil {
		t.Fatal(err)
	}
	if got := version("after a row write"); got != original {
		t.Fatalf("a pool row write changed the version: %q -> %q", original, got)
	}
	rename("names-unbound", "Spare v2")
	if got := version("after an unbound rename"); got != original {
		t.Fatalf("renaming an unbound pool changed the version: %q -> %q", original, got)
	}

	rename("names-bound", "Buyers")
	renamed := version("after a bound rename")
	if renamed == original {
		t.Fatal("renaming a bound pool left the version unchanged")
	}
	rename("names-bound", "Customers")
	if restored := version("after renaming back"); restored == original || restored == renamed {
		t.Fatalf("renaming a bound pool back produced an earlier version %q (original %q, renamed %q)", restored, original, renamed)
	}
}
