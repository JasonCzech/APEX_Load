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

func TestBulkWriteDataPoolRowsIfUnchanged(t *testing.T) {
	store, err := NewSQLiteStore(t.TempDir() + "/apexload.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	exerciseBulkWriteDataPoolRowsIfUnchanged(t, store)
}

// exerciseBulkWriteDataPoolRowsIfUnchanged covers the guarded bulk row write
// of an import: a data pool other than the client read it (its updated_at,
// rows revision or columns), or gone, keeps its rows with ErrDataPoolChanged;
// rows other than the import was prepared against keep them without an
// error; a data pool and rows exactly as expected take the write. The
// expectation is checked inside the write's own transaction, so a change
// made after the caller's read (here, between its read and this call) is
// refused. The Postgres test runs it as written.
func exerciseBulkWriteDataPoolRowsIfUnchanged(t *testing.T, store *SQLiteStore) {
	t.Helper()
	pool := &SharedDataPool{ID: "5b1d6f20-7c3a-4e8b-9d2f-1a0c9e8d7b6a", Name: "Guarded", ProjectID: DefaultProjectID, Columns: []string{"email", "tier"}}
	if err := store.InsertDataPool(pool); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveDataPoolRow(&SharedDataPoolRow{ID: "row-kept", PoolID: pool.ID, Data: map[string]string{"email": "kept@example.test"}}); err != nil {
		t.Fatal(err)
	}
	incoming := func() []*SharedDataPoolRow {
		return []*SharedDataPoolRow{{ID: "row-new-" + time.Now().Format("150405.000000000"), PoolID: pool.ID, Data: map[string]string{"email": "new@example.test"}}}
	}
	rowIDs := func() []string {
		rows, err := store.ListDataPoolRows(pool.ID)
		if err != nil {
			t.Fatal(err)
		}
		ids := make([]string, len(rows))
		for i, row := range rows {
			ids[i] = row.ID
		}
		return ids
	}
	// The client reads the data pool.
	read, err := store.GetDataPool(pool.ID)
	if err != nil {
		t.Fatal(err)
	}
	readAt := read.UpdatedAt
	revision, count, err := store.DataPoolRowsPageState(pool.ID)
	if err != nil {
		t.Fatal(err)
	}
	fingerprint, _, err := store.DataPoolRowsRevision(pool.ID)
	if err != nil {
		t.Fatal(err)
	}
	asRead := DataPoolExpectation{UpdatedAt: &readAt, RowsRevision: revision, Columns: []string{"email", "tier"}, HasColumns: true}

	other := readAt.Add(time.Second)
	for name, expect := range map[string]DataPoolExpectation{
		"updated_at":    {UpdatedAt: &other},
		"rows revision": {UpdatedAt: &readAt, RowsRevision: revision + "0"},
		"columns":       {UpdatedAt: &readAt, RowsRevision: revision, Columns: []string{"email"}, HasColumns: true},
		"column order":  {Columns: []string{"tier", "email"}, HasColumns: true},
	} {
		for _, replace := range []bool{true, false} {
			applied, err := store.BulkWriteDataPoolRowsIfUnchanged(pool.ID, incoming(), replace, DataPoolBulkWriteGuard{Expect: expect, ExistingRowsFingerprint: fingerprint})
			if !errors.Is(err, ErrDataPoolChanged) || applied {
				t.Fatalf("write (replace=%v) expecting another %s = %v, %v; want ErrDataPoolChanged", replace, name, applied, err)
			}
		}
		if ids := rowIDs(); len(ids) != 1 || ids[0] != "row-kept" {
			t.Fatalf("a write expecting another %s changed the rows: %v", name, ids)
		}
	}
	// The data pool is as read, but the rows the import was prepared against
	// are not: no error, nothing written.
	if applied, err := store.BulkWriteDataPoolRowsIfUnchanged(pool.ID, incoming(), true, DataPoolBulkWriteGuard{Expect: asRead, ExistingRowsFingerprint: "stale"}); err != nil || applied {
		t.Fatalf("write over rows other than prepared against = %v, %v; want not applied", applied, err)
	}
	if applied, err := store.BulkWriteDataPoolRowsIfUnchanged(pool.ID, incoming(), false, DataPoolBulkWriteGuard{Expect: asRead, ExistingRowCount: count + 1, HasExistingRowCount: true}); err != nil || applied {
		t.Fatalf("write over another row count = %v, %v; want not applied", applied, err)
	}
	if _, err := store.BulkWriteDataPoolRowsIfUnchanged(pool.ID, incoming(), false, DataPoolBulkWriteGuard{ExistingRowCount: -1, HasExistingRowCount: true}); err == nil {
		t.Fatal("a negative expected row count was accepted")
	}
	if ids := rowIDs(); len(ids) != 1 || ids[0] != "row-kept" {
		t.Fatalf("refused writes changed the rows: %v", ids)
	}

	// Someone renames the data pool after the client read it: the write that
	// names it as read is refused, though the rows are still as prepared.
	renamed := *read
	renamed.Name = "Renamed"
	if ok, err := store.UpdateDataPoolIfUnchanged(&renamed, readAt); err != nil || !ok {
		t.Fatalf("rename = %v, %v", ok, err)
	}
	if applied, err := store.BulkWriteDataPoolRowsIfUnchanged(pool.ID, incoming(), true, DataPoolBulkWriteGuard{Expect: asRead, ExistingRowsFingerprint: fingerprint}); !errors.Is(err, ErrDataPoolChanged) || applied {
		t.Fatalf("write into a data pool renamed since the read = %v, %v; want ErrDataPoolChanged", applied, err)
	}
	if ids := rowIDs(); len(ids) != 1 || ids[0] != "row-kept" {
		t.Fatalf("the refused write changed the rows: %v", ids)
	}

	// As it is now: an append, then a replacement, each guarded.
	current, err := store.GetDataPool(pool.ID)
	if err != nil {
		t.Fatal(err)
	}
	now := current.UpdatedAt
	appended := incoming()
	if applied, err := store.BulkWriteDataPoolRowsIfUnchanged(pool.ID, appended, false, DataPoolBulkWriteGuard{Expect: DataPoolExpectation{UpdatedAt: &now, RowsRevision: revision, Columns: []string{"email", "tier"}, HasColumns: true}, ExistingRowsFingerprint: fingerprint}); err != nil || !applied {
		t.Fatalf("guarded append = %v, %v", applied, err)
	}
	if ids := rowIDs(); len(ids) != 2 {
		t.Fatalf("rows after the append: %v", ids)
	}
	// The append moved the rows revision on: the same expectation is stale.
	if applied, err := store.BulkWriteDataPoolRowsIfUnchanged(pool.ID, incoming(), false, DataPoolBulkWriteGuard{Expect: DataPoolExpectation{RowsRevision: revision}}); !errors.Is(err, ErrDataPoolChanged) || applied {
		t.Fatalf("write expecting the rows revision before the append = %v, %v; want ErrDataPoolChanged", applied, err)
	}
	revision, count, err = store.DataPoolRowsPageState(pool.ID)
	if err != nil {
		t.Fatal(err)
	}
	replacement := incoming()
	if applied, err := store.BulkWriteDataPoolRowsIfUnchanged(pool.ID, replacement, true, DataPoolBulkWriteGuard{Expect: DataPoolExpectation{UpdatedAt: &now, RowsRevision: revision}, ExistingRowCount: count, HasExistingRowCount: true}); err != nil || !applied {
		t.Fatalf("guarded replacement = %v, %v", applied, err)
	}
	if ids := rowIDs(); len(ids) != 1 || ids[0] != replacement[0].ID {
		t.Fatalf("rows after the replacement: %v", ids)
	}

	// A data pool deleted since the read is a changed one, not an unknown one.
	if err := store.DeleteDataPool(pool.ID); err != nil {
		t.Fatal(err)
	}
	if applied, err := store.BulkWriteDataPoolRowsIfUnchanged(pool.ID, incoming(), true, DataPoolBulkWriteGuard{Expect: DataPoolExpectation{UpdatedAt: &now}}); !errors.Is(err, ErrDataPoolChanged) || applied {
		t.Fatalf("write into a deleted data pool = %v, %v; want ErrDataPoolChanged", applied, err)
	}
}

func TestGuardedBulkWriteWaitsForAnEditOfTheDataPool(t *testing.T) {
	store, err := NewSQLiteStore(t.TempDir() + "/apexload.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	exerciseGuardedBulkWriteBehindAnEdit(t, store)
}

// exerciseGuardedBulkWriteBehindAnEdit starts a guarded bulk write while
// another transaction holds the data pool's lock, then has that transaction
// rename the data pool and commit. The write must wait for the lock and then
// be refused: its expectation is checked under the lock, not before it. (A
// check made before the lock would have read the data pool as it still was
// and gone on to write.) The Postgres test runs it as written; on SQLite,
// whose store has one connection, every transaction waits its turn anyway.
func exerciseGuardedBulkWriteBehindAnEdit(t *testing.T, store *SQLiteStore) {
	t.Helper()
	pool := &SharedDataPool{ID: "7e2a9c40-3d5b-4a6f-8b1e-2c0d9f8e7a6b", Name: "Contended", ProjectID: DefaultProjectID, Columns: []string{"email"}}
	if err := store.InsertDataPool(pool); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveDataPoolRow(&SharedDataPoolRow{ID: "row-contended", PoolID: pool.ID, Data: map[string]string{"email": "kept@example.test"}}); err != nil {
		t.Fatal(err)
	}
	read, err := store.GetDataPool(pool.ID)
	if err != nil {
		t.Fatal(err)
	}
	readAt := read.UpdatedAt

	// Another writer takes the data pool's lock.
	tx, err := store.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := lockDataPoolParentForMutation(tx, pool.ID); err != nil {
		t.Fatal(err)
	}
	type outcome struct {
		applied bool
		err     error
	}
	done := make(chan outcome, 1)
	go func() {
		rows := []*SharedDataPoolRow{{ID: "row-late", PoolID: pool.ID, Data: map[string]string{"email": "late@example.test"}}}
		applied, err := store.BulkWriteDataPoolRowsIfUnchanged(pool.ID, rows, true, DataPoolBulkWriteGuard{Expect: DataPoolExpectation{UpdatedAt: &readAt}})
		done <- outcome{applied, err}
	}()
	select {
	case early := <-done:
		t.Fatalf("the guarded write finished while the data pool was locked: %v, %v", early.applied, early.err)
	case <-time.After(300 * time.Millisecond):
	}
	// It renames the data pool and commits.
	if _, err := tx.Exec(`UPDATE shared_data_pools SET name = ?, updated_at = ? WHERE id = ?`, "Renamed", readAt.Add(time.Second), pool.ID); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	select {
	case late := <-done:
		if !errors.Is(late.err, ErrDataPoolChanged) || late.applied {
			t.Fatalf("guarded write behind a rename = %v, %v; want ErrDataPoolChanged", late.applied, late.err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the guarded write did not finish after the lock was released")
	}
	rows, err := store.ListDataPoolRows(pool.ID)
	if err != nil || len(rows) != 1 || rows[0].ID != "row-contended" {
		t.Fatalf("rows after the refused write = %v, %v", rows, err)
	}
}
