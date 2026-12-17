package storage

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestApplyDataPoolCommitReplaceCopyAndFilteredCopy(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "commit.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	pool := &SharedDataPool{
		ID:          "pool-src",
		Name:        "Customers",
		Description: "Primary accounts",
		Columns:     []string{"id", "region", "tier"},
		ProjectID:   DefaultProjectID,
	}
	if err := store.SaveDataPool(pool); err != nil {
		t.Fatal(err)
	}
	seedRows := []*SharedDataPoolRow{
		{ID: "r1", Data: map[string]string{"id": "10", "region": "east", "tier": "gold"}, Status: "active"},
		{ID: "r2", Data: map[string]string{"id": "2", "region": "west", "tier": "silver"}, Status: "consumed"},
		{ID: "r3", Data: map[string]string{"id": "3", "region": "east", "tier": "bronze"}, Status: "active"},
	}
	if err := store.BulkReplaceDataPoolRows(pool.ID, seedRows, true); err != nil {
		t.Fatal(err)
	}
	loadedPool, err := store.GetDataPool(pool.ID)
	if err != nil {
		t.Fatal(err)
	}
	rev, _, err := store.DataPoolRowsPageState(pool.ID)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Dry-run replace previews candidate state without mutating rows.
	dry, err := store.ApplyDataPoolCommit(DataPoolCommitSpec{
		PoolID:     pool.ID,
		Replace:    true,
		DryRun:     true,
		Expect:     &DataPoolExpectation{UpdatedAt: &loadedPool.UpdatedAt, RowsRevision: rev},
		Columns:    []string{"id", "region"},
		HasColumns: true,
		UpdatedRows: map[string]map[string]string{
			"r1": {"id": "10", "region": "north"},
		},
		DeletedRowIDs: []string{"r3"},
		AddedRows: []map[string]string{
			{"id": "4", "region": "east"},
		},
	})
	if err != nil {
		t.Fatalf("dry-run failed: %v", err)
	}
	if dry.RowCount != 3 || dry.ActiveRowCount != 2 {
		t.Fatalf("dry count=%d active=%d, want 3 and 2", dry.RowCount, dry.ActiveRowCount)
	}
	afterDryRows, err := store.ListDataPoolRows(pool.ID)
	if err != nil || len(afterDryRows) != 3 || afterDryRows[0].Data["tier"] != "gold" {
		t.Fatalf("dry-run mutated source rows: %v %+v", err, afterDryRows)
	}

	// 2. Filtered copy with staged overlay creates a new sorted pool and is idempotent on TargetPoolID.
	filteredCopySpec := DataPoolCommitSpec{
		PoolID:  pool.ID,
		Replace: false,
		Expect:  &DataPoolExpectation{RowsRevision: rev},
		UpdatedRows: map[string]map[string]string{
			"r1": {"id": "10", "region": "east", "tier": "platinum"},
		},
		AddedRows: []map[string]string{
			{"id": "1", "region": "east", "tier": "gold"},
		},
		FilterQuery: &DataPoolFilterSpec{
			ColumnFilters: map[string][]string{"region": {"east"}},
			Sort:          "id",
			Order:         "asc",
		},
		TargetPoolID:      "pool-filtered",
		TargetName:        "East filtered",
		TargetDescription: "Sorted east accounts",
	}
	filteredCopy, err := store.ApplyDataPoolCommit(filteredCopySpec)
	if err != nil {
		t.Fatalf("filtered copy failed: %v", err)
	}
	if filteredCopy.RowCount != 3 || filteredCopy.Replayed {
		t.Fatalf("filteredCopy = %+v, want RowCount=3 Replayed=false", filteredCopy)
	}
	copiedRows, err := store.ListDataPoolRows("pool-filtered")
	if err != nil {
		t.Fatal(err)
	}
	gotOrder := []string{copiedRows[0].Data["id"], copiedRows[1].Data["id"], copiedRows[2].Data["id"]}
	if strings.Join(gotOrder, ",") != "1,3,10" || copiedRows[2].Data["tier"] != "platinum" {
		t.Fatalf("copied rows = %+v, want sorted ids [1,3,10] and r1 tier=platinum", copiedRows)
	}
	// Source pool remains untouched.
	srcAfterCopy, _ := store.ListDataPoolRows(pool.ID)
	if len(srcAfterCopy) != 3 || srcAfterCopy[0].Data["tier"] != "gold" {
		t.Fatalf("copy mutated source pool: %+v", srcAfterCopy)
	}

	// Idempotent replay on same TargetPoolID and options; conflict on mismatched name or options.
	replayed, err := store.ApplyDataPoolCommit(filteredCopySpec)
	if err != nil || !replayed.Replayed || replayed.RowCount != 3 {
		t.Fatalf("replay = %+v err=%v, want Replayed=true RowCount=3", replayed, err)
	}
	if _, err := store.ApplyDataPoolCommit(DataPoolCommitSpec{
		PoolID:       pool.ID,
		Replace:      false,
		TargetPoolID: "pool-filtered",
		TargetName:   "Different name",
	}); !errors.Is(err, ErrDataPoolIDExists) {
		t.Fatalf("mismatched replay err = %v, want ErrDataPoolIDExists", err)
	}

	// 3. Stale Expect rejects replace without writing; current Expect commits replace in place.
	staleTime := loadedPool.UpdatedAt.Add(-time.Minute)
	if _, err := store.ApplyDataPoolCommit(DataPoolCommitSpec{
		PoolID:  pool.ID,
		Replace: true,
		Expect:  &DataPoolExpectation{UpdatedAt: &staleTime, RowsRevision: rev},
	}); !errors.Is(err, ErrDataPoolChanged) {
		t.Fatalf("stale replace err = %v, want ErrDataPoolChanged", err)
	}

	// Validate error rolls back atomically.
	sentinelErr := errors.New("validation failed")
	if _, err := store.ApplyDataPoolCommit(DataPoolCommitSpec{
		PoolID:        pool.ID,
		Replace:       true,
		Expect:        &DataPoolExpectation{UpdatedAt: &loadedPool.UpdatedAt, RowsRevision: rev},
		DeletedRowIDs: []string{"r3"},
		Validate:      func(_ *SharedDataPool, _ []*SharedDataPoolRow, _ []DataPoolScriptLink) error { return sentinelErr },
	}); !errors.Is(err, sentinelErr) {
		t.Fatalf("validate err = %v, want sentinelErr", err)
	}
	// Missing updated row id rejects replace with ErrDataPoolChanged.
	if _, err := store.ApplyDataPoolCommit(DataPoolCommitSpec{
		PoolID:      pool.ID,
		Replace:     true,
		UpdatedRows: map[string]map[string]string{"missing-row": {"id": "1"}},
	}); !errors.Is(err, ErrDataPoolChanged) {
		t.Fatalf("missing updated row err = %v, want ErrDataPoolChanged", err)
	}
	stillThree, _ := store.ListDataPoolRows(pool.ID)
	if len(stillThree) != 3 {
		t.Fatalf("failed validate leaked changes: %d rows", len(stillThree))
	}

	replaced, err := store.ApplyDataPoolCommit(DataPoolCommitSpec{
		PoolID:     pool.ID,
		Replace:    true,
		Expect:     &DataPoolExpectation{UpdatedAt: &loadedPool.UpdatedAt, RowsRevision: rev},
		Columns:    []string{"id", "region"},
		HasColumns: true,
		UpdatedRows: map[string]map[string]string{
			"r1": {"id": "10", "region": "north"},
		},
		DeletedRowIDs: []string{"r3"},
		AddedRows: []map[string]string{
			{"id": "4", "region": "south"},
		},
	})
	if err != nil {
		t.Fatalf("replace commit failed: %v", err)
	}
	if replaced.RowCount != 3 || replaced.ActiveRowCount != 2 {
		t.Fatalf("replaced count=%d active=%d, want 3 and 2", replaced.RowCount, replaced.ActiveRowCount)
	}
	finalRows, err := store.ListDataPoolRows(pool.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(finalRows) != 3 {
		t.Fatalf("final rows len = %d, want 3", len(finalRows))
	}
	if finalRows[0].ID != "r1" || finalRows[0].Version != 2 || finalRows[0].Data["region"] != "north" {
		t.Fatalf("r1 after replace = %+v", finalRows[0])
	}
	if _, hasRemovedCol := finalRows[1].Data["tier"]; hasRemovedCol || finalRows[1].Version != 2 || finalRows[1].Status != "consumed" {
		t.Fatalf("r2 after column strip = %+v, want tier stripped, version=2, status=consumed", finalRows[1])
	}
	if finalRows[2].Data["id"] != "4" || finalRows[2].Data["region"] != "south" {
		t.Fatalf("added row = %+v", finalRows[2])
	}

	// 4. Archived pool refuses replace.
	now := time.Now().UTC().Truncate(time.Microsecond)
	poolAfter, err := store.GetDataPool(pool.ID)
	if err != nil {
		t.Fatal(err)
	}
	poolAfter.ArchivedAt = &now
	if ok, err := store.UpdateDataPoolIfUnchanged(poolAfter, poolAfter.UpdatedAt); err != nil || !ok {
		t.Fatalf("archive pool: ok=%v err=%v", ok, err)
	}
	if _, err := store.ApplyDataPoolCommit(DataPoolCommitSpec{
		PoolID:  pool.ID,
		Replace: true,
	}); !errors.Is(err, ErrDataPoolArchived) {
		t.Fatalf("archived replace err = %v, want ErrDataPoolArchived", err)
	}
}

func TestApplyDataPoolCommitPreservesMultiPageRowsBeyondPage1(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "multipage.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	pool := &SharedDataPool{ID: "pool-big", Name: "Big", Columns: []string{"k"}, ProjectID: DefaultProjectID}
	if err := store.SaveDataPool(pool); err != nil {
		t.Fatal(err)
	}
	rows := make([]*SharedDataPoolRow, 150)
	for i := range rows {
		rows[i] = &SharedDataPoolRow{ID: fmt.Sprintf("row-%03d", i), Data: map[string]string{"k": fmt.Sprintf("v-%03d", i)}}
	}
	if err := store.BulkReplaceDataPoolRows(pool.ID, rows, true); err != nil {
		t.Fatal(err)
	}
	res, err := store.ApplyDataPoolCommit(DataPoolCommitSpec{
		PoolID:        pool.ID,
		Replace:       true,
		UpdatedRows:   map[string]map[string]string{"row-000": {"k": "edited-0"}},
		DeletedRowIDs: []string{"row-001"},
		AddedRows:     []map[string]string{{"k": "added-last"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.RowCount != 150 {
		t.Fatalf("RowCount = %d, want 150", res.RowCount)
	}
	after, err := store.ListDataPoolRows(pool.ID)
	if err != nil || len(after) != 150 || after[148].ID != "row-149" || after[149].Data["k"] != "added-last" {
		t.Fatalf("tail after replace = %v len=%d", err, len(after))
	}

	// Copy mode fails with ErrDataPoolChanged when an edited row ID no longer exists,
	// and idempotency replay validates commit options while returning exact active row counts.
	if _, err := store.ApplyDataPoolCommit(DataPoolCommitSpec{
		PoolID:      pool.ID,
		Replace:     false,
		TargetName:  "Missing update copy",
		UpdatedRows: map[string]map[string]string{"row-does-not-exist": {"k": "x"}},
	}); !errors.Is(err, ErrDataPoolChanged) {
		t.Fatalf("copy missing edited row err = %v, want ErrDataPoolChanged", err)
	}

	idempID := "22222222-2222-4222-8222-222222222222"
	copySpec := DataPoolCommitSpec{
		PoolID:            pool.ID,
		Replace:           false,
		TargetPoolID:      idempID,
		TargetName:        "Filtered Copy",
		TargetDescription: "only row-149",
		FilterQuery:       &DataPoolFilterSpec{Search: "v-149"},
	}
	firstCopy, err := store.ApplyDataPoolCommit(copySpec)
	if err != nil {
		t.Fatal(err)
	}
	if firstCopy.Replayed || firstCopy.RowCount != 1 || firstCopy.ActiveRowCount != 1 {
		t.Fatalf("firstCopy = %+v", firstCopy)
	}
	replayCopy, err := store.ApplyDataPoolCommit(copySpec)
	if err != nil {
		t.Fatal(err)
	}
	if !replayCopy.Replayed || replayCopy.RowCount != 1 || replayCopy.ActiveRowCount != 1 || replayCopy.Pool.Description != "only row-149" {
		t.Fatalf("replayCopy = %+v", replayCopy)
	}
	mismatchSpec := copySpec
	mismatchSpec.FilterQuery = &DataPoolFilterSpec{Search: "v-148"}
	if _, err := store.ApplyDataPoolCommit(mismatchSpec); !errors.Is(err, ErrDataPoolIDExists) {
		t.Fatalf("mismatched replay filter err = %v, want ErrDataPoolIDExists", err)
	}

	// Simulate process restart / HA replica where in-memory commit digest map does not have idempID:
	// while source pool matches spec, candidate validation must still reject mismatched specs and replay matching ones.
	store.dataPoolCommitDigestsMu.Lock()
	delete(store.dataPoolCommitDigests, idempID)
	store.dataPoolCommitDigestsMu.Unlock()

	if _, err := store.ApplyDataPoolCommit(mismatchSpec); !errors.Is(err, ErrDataPoolIDExists) {
		t.Fatalf("cold-replay mismatched filter err = %v, want ErrDataPoolIDExists", err)
	}
	badUpdateSpec := copySpec
	badUpdateSpec.UpdatedRows = map[string]map[string]string{"nonexistent": {"k": "x"}}
	if _, err := store.ApplyDataPoolCommit(badUpdateSpec); !errors.Is(err, ErrDataPoolIDExists) {
		t.Fatalf("cold-replay invalid updated row err = %v, want ErrDataPoolIDExists", err)
	}
	coldReplay, err := store.ApplyDataPoolCommit(copySpec)
	if err != nil {
		t.Fatalf("cold-replay valid copy err = %v", err)
	}
	if !coldReplay.Replayed || coldReplay.RowCount != 1 {
		t.Fatalf("coldReplay = %+v, want Replayed=true RowCount=1", coldReplay)
	}
}
