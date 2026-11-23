package storage

import (
	"path/filepath"
	"testing"
)

func TestDataPoolRowPagingStateTracksEveryMutationPath(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "data-pool-paging-mutations.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()
	pool := &SharedDataPool{ID: "paging-mutation-pool", Name: "Paging mutations"}
	if err := store.SaveDataPool(pool); err != nil {
		t.Fatalf("SaveDataPool: %v", err)
	}
	assertDataPoolPagingState(t, store, pool.ID, "0", 0)

	row := &SharedDataPoolRow{
		ID:     "row-upsert",
		PoolID: pool.ID,
		Data:   map[string]string{"value": "created"},
	}
	if err := store.SaveDataPoolRow(row); err != nil {
		t.Fatalf("SaveDataPoolRow create: %v", err)
	}
	assertDataPoolPagingState(t, store, pool.ID, "1", 1)

	row.Data["value"] = "upserted"
	if err := store.SaveDataPoolRow(row); err != nil {
		t.Fatalf("SaveDataPoolRow upsert: %v", err)
	}
	assertDataPoolPagingState(t, store, pool.ID, "2", 1)

	current, err := store.GetDataPoolRowFromPool(pool.ID, row.ID)
	if err != nil {
		t.Fatalf("GetDataPoolRowFromPool: %v", err)
	}
	current.Data["value"] = "optimistic update"
	staleVersion := current.Version
	if updated, err := store.UpdateDataPoolRowIfVersion(pool.ID, current, current.Version); err != nil || !updated {
		t.Fatalf("UpdateDataPoolRowIfVersion updated=%v err=%v", updated, err)
	}
	assertDataPoolPagingState(t, store, pool.ID, "3", 1)
	if updated, err := store.UpdateDataPoolRowIfVersion(pool.ID, current, staleVersion); err != nil || updated {
		t.Fatalf("stale UpdateDataPoolRowIfVersion updated=%v err=%v", updated, err)
	}
	assertDataPoolPagingState(t, store, pool.ID, "3", 1)

	if err := store.BulkReplaceDataPoolRows(pool.ID, []*SharedDataPoolRow{
		{ID: "row-bulk-a", Data: map[string]string{"value": "bulk-a"}},
		{ID: "row-bulk-b", Data: map[string]string{"value": "bulk-b"}},
	}, false); err != nil {
		t.Fatalf("BulkReplaceDataPoolRows append: %v", err)
	}
	assertDataPoolPagingState(t, store, pool.ID, "4", 3)

	existing, err := store.ListDataPoolRows(pool.ID)
	if err != nil {
		t.Fatalf("ListDataPoolRows before guarded append: %v", err)
	}
	if applied, err := store.BulkAppendDataPoolRowsIfUnchanged(
		pool.ID,
		[]*SharedDataPoolRow{{ID: "row-guarded-append", Data: map[string]string{"value": "guarded"}}},
		existing,
	); err != nil || !applied {
		t.Fatalf("BulkAppendDataPoolRowsIfUnchanged applied=%v err=%v", applied, err)
	}
	assertDataPoolPagingState(t, store, pool.ID, "5", 4)

	if applied, err := store.BulkReplaceDataPoolRowsIfCount(
		pool.ID,
		[]*SharedDataPoolRow{{ID: "row-count-replacement", Data: map[string]string{"value": "count"}}},
		true,
		3,
	); err != nil || applied {
		t.Fatalf("stale BulkReplaceDataPoolRowsIfCount applied=%v err=%v", applied, err)
	}
	assertDataPoolPagingState(t, store, pool.ID, "5", 4)
	if applied, err := store.BulkReplaceDataPoolRowsIfCount(
		pool.ID,
		[]*SharedDataPoolRow{{ID: "row-count-replacement", Data: map[string]string{"value": "count"}}},
		true,
		4,
	); err != nil || !applied {
		t.Fatalf("BulkReplaceDataPoolRowsIfCount applied=%v err=%v", applied, err)
	}
	assertDataPoolPagingState(t, store, pool.ID, "6", 1)

	contentRevision, count, err := store.DataPoolRowsRevision(pool.ID)
	if err != nil {
		t.Fatalf("DataPoolRowsRevision: %v", err)
	}
	if count != 1 {
		t.Fatalf("content revision row count = %d, want 1", count)
	}
	if applied, err := store.BulkReplaceDataPoolRowsIfRevision(
		pool.ID,
		[]*SharedDataPoolRow{{ID: "row-revision-replacement", Data: map[string]string{"value": "revision"}}},
		contentRevision,
	); err != nil || !applied {
		t.Fatalf("BulkReplaceDataPoolRowsIfRevision applied=%v err=%v", applied, err)
	}
	assertDataPoolPagingState(t, store, pool.ID, "7", 1)

	if err := store.BulkReplaceDataPoolRows(pool.ID, nil, true); err != nil {
		t.Fatalf("BulkReplaceDataPoolRows deplete: %v", err)
	}
	assertDataPoolPagingState(t, store, pool.ID, "8", 0)

	if err := store.SaveDataPoolRow(&SharedDataPoolRow{
		ID: "row-legacy-delete", PoolID: pool.ID, Data: map[string]string{"value": "legacy delete"},
	}); err != nil {
		t.Fatalf("SaveDataPoolRow before DeleteDataPoolRow: %v", err)
	}
	assertDataPoolPagingState(t, store, pool.ID, "9", 1)
	if err := store.DeleteDataPoolRow("row-legacy-delete"); err != nil {
		t.Fatalf("DeleteDataPoolRow: %v", err)
	}
	assertDataPoolPagingState(t, store, pool.ID, "10", 0)

	if err := store.SaveDataPoolRow(&SharedDataPoolRow{
		ID: "row-scoped-delete", PoolID: pool.ID, Data: map[string]string{"value": "scoped delete"},
	}); err != nil {
		t.Fatalf("SaveDataPoolRow before DeleteDataPoolRowFromPool: %v", err)
	}
	assertDataPoolPagingState(t, store, pool.ID, "11", 1)
	if deleted, err := store.DeleteDataPoolRowFromPool(pool.ID, "row-scoped-delete"); err != nil || !deleted {
		t.Fatalf("DeleteDataPoolRowFromPool deleted=%v err=%v", deleted, err)
	}
	assertDataPoolPagingState(t, store, pool.ID, "12", 0)
	if deleted, err := store.DeleteDataPoolRowFromPool(pool.ID, "missing"); err != nil || deleted {
		t.Fatalf("missing DeleteDataPoolRowFromPool deleted=%v err=%v", deleted, err)
	}
	assertDataPoolPagingState(t, store, pool.ID, "12", 0)
}

func assertDataPoolPagingState(t *testing.T, store *SQLiteStore, poolID, wantRevision string, wantCount int) {
	t.Helper()
	revision, count, err := store.DataPoolRowsPageState(poolID)
	if err != nil {
		t.Fatalf("DataPoolRowsPageState(%q): %v", poolID, err)
	}
	if revision != wantRevision || count != wantCount {
		t.Fatalf(
			"DataPoolRowsPageState(%q) = revision %q count %d, want revision %q count %d",
			poolID,
			revision,
			count,
			wantRevision,
			wantCount,
		)
	}
}
