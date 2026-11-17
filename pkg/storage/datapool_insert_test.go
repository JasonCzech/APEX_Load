package storage

import (
	"errors"
	"sync"
	"testing"
	"time"
)

func TestInsertDataPoolCreatesAnIDOnce(t *testing.T) {
	store, err := NewSQLiteStore(t.TempDir() + "/apexload.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	exerciseInsertDataPoolOnce(t, store)
}

// exerciseInsertDataPoolOnce covers the insert-only create: a new data pool
// is exactly as created (updated_at equals created_at, rows revision 0), a
// taken id is refused (ErrDataPoolIDExists) and the data pool there is left
// as it was, and concurrent creates of one id create it once. The Postgres test runs it
// as written.
func exerciseInsertDataPoolOnce(t *testing.T, store *SQLiteStore) {
	t.Helper()
	first := &SharedDataPool{ID: "3d0b3c4e-5a8f-4f53-9f8e-1c2b7a6d9e01", Name: "First", ProjectID: DefaultProjectID, Columns: []string{"email"}}
	if err := store.InsertDataPool(first); err != nil {
		t.Fatal(err)
	}
	// As created: updated_at equals created_at exactly, and the rows revision is 0.
	stored, err := store.GetDataPool(first.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !stored.UpdatedAt.Equal(stored.CreatedAt) || !first.UpdatedAt.Equal(first.CreatedAt) {
		t.Fatalf("a new data pool's updated_at = %v, created_at = %v; want them equal", stored.UpdatedAt, stored.CreatedAt)
	}
	if revision, count, err := store.DataPoolRowsPageState(first.ID); err != nil || revision != "0" || count != 0 {
		t.Fatalf("a new data pool's rows revision = %q (%d rows), %v; want 0, the dashboard's creation baseline", revision, count, err)
	}
	if err := store.InsertDataPool(&SharedDataPool{ID: first.ID, Name: "Second", ProjectID: DefaultProjectID, Columns: []string{"other"}}); !errors.Is(err, ErrDataPoolIDExists) {
		t.Fatalf("insert of a taken id = %v, want ErrDataPoolIDExists", err)
	}
	stored, err = store.GetDataPool(first.ID)
	if err != nil || stored.Name != "First" || len(stored.Columns) != 1 || stored.Columns[0] != "email" {
		t.Fatalf("data pool after the refused insert = %#v, %v", stored, err)
	}

	const racers = 8
	id := "7a4c2e1f-9b3d-4e6a-8c5f-2d1e0b9a8c7d"
	var wg sync.WaitGroup
	results := make([]error, racers)
	for index := range racers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[index] = store.InsertDataPool(&SharedDataPool{ID: id, Name: "Racer", ProjectID: DefaultProjectID})
		}()
	}
	wg.Wait()
	created := 0
	for _, err := range results {
		switch {
		case err == nil:
			created++
		case errors.Is(err, ErrDataPoolIDExists):
		default:
			t.Fatalf("concurrent insert failed: %v", err)
		}
	}
	if created != 1 {
		t.Fatalf("concurrent inserts of one id created it %d times, want once", created)
	}
}

func TestDeleteDataPoolIfUnchanged(t *testing.T) {
	store, err := NewSQLiteStore(t.TempDir() + "/apexload.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	exerciseDeleteDataPoolIfUnchanged(t, store)
}

// exerciseDeleteDataPoolIfUnchanged covers the conditional delete: a data
// pool other than expected (its updated_at, rows revision or columns) is
// kept with ErrDataPoolChanged; one exactly as expected is deleted. The
// Postgres test runs it as written.
func exerciseDeleteDataPoolIfUnchanged(t *testing.T, store *SQLiteStore) {
	t.Helper()
	pool := &SharedDataPool{ID: "9c3e7a10-2b4d-4f6e-8a1c-0d9b8e7f6a5c", Name: "Conditional", ProjectID: DefaultProjectID, Columns: []string{"email", "tier"}}
	if err := store.InsertDataPool(pool); err != nil {
		t.Fatal(err)
	}
	created := pool.UpdatedAt
	other := created.Add(time.Second)
	exists := func() bool {
		_, err := store.GetDataPool(pool.ID)
		return err == nil
	}
	for name, expect := range map[string]DataPoolExpectation{
		"updated_at":    {UpdatedAt: &other},
		"rows revision": {UpdatedAt: &created, RowsRevision: "1"},
		"columns":       {UpdatedAt: &created, RowsRevision: "0", Columns: []string{"email"}, HasColumns: true},
		"column order":  {Columns: []string{"tier", "email"}, HasColumns: true},
	} {
		if err := store.DeleteDataPoolIfUnchanged(pool.ID, expect); !errors.Is(err, ErrDataPoolChanged) {
			t.Fatalf("delete expecting another %s = %v, want ErrDataPoolChanged", name, err)
		}
		if !exists() {
			t.Fatalf("delete expecting another %s deleted the data pool", name)
		}
	}
	// A row added since: the rows revision moved on.
	if err := store.SaveDataPoolRow(&SharedDataPoolRow{ID: "row-cond", PoolID: pool.ID, Data: map[string]string{"email": "a@example.test"}}); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteDataPoolIfUnchanged(pool.ID, DataPoolExpectation{UpdatedAt: &created, RowsRevision: "0"}); !errors.Is(err, ErrDataPoolChanged) || !exists() {
		t.Fatalf("delete of a data pool with a row added since = %v (exists %v), want ErrDataPoolChanged", err, exists())
	}
	revision, _, err := store.DataPoolRowsPageState(pool.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteDataPoolIfUnchanged(pool.ID, DataPoolExpectation{UpdatedAt: &created, RowsRevision: revision, Columns: []string{"email", "tier"}, HasColumns: true}); err != nil || exists() {
		t.Fatalf("delete of the data pool as expected = %v (exists %v), want deleted", err, exists())
	}
}
