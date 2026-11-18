package storage

import (
	"fmt"
	"testing"
	"time"
)

func TestDataPoolActiveRowPaging(t *testing.T) {
	store, err := NewSQLiteStore(t.TempDir() + "/apexload.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	exerciseDataPoolActiveRowPaging(t, store)
}

// exerciseDataPoolActiveRowPaging covers paging and counting only the rows a
// run reads, and the rows revision of rows already read; the Postgres test
// runs it as written.
func exerciseDataPoolActiveRowPaging(t *testing.T, store *SQLiteStore) {
	t.Helper()
	pool := &SharedDataPool{ID: "pool-active-rows", Name: "Active rows", ProjectID: DefaultProjectID}
	if err := store.SaveDataPool(pool); err != nil {
		t.Fatal(err)
	}
	// Every status spelling a run skips, mixed with active rows and statuses
	// a run reads (blank, a tag, other letter case).
	// Statuses the database cannot judge are judged by the Go rule: tabs,
	// newlines and no-break spaces trim, U+0130 lowers to "i" (so
	// "\u0130nactive" is inactive), and fullwidth letters stay distinct.
	statuses := []string{"disabled", "active", " Consumed ", "", "USED", "ready", "inactive", "exhausted", "Active", "disabled",
		"disabled\t", "exhausted\n", "\u00a0used\u00a0", "\tInActive\r\n", "\u0130nactive", "\uff24\uff29\uff33\uff21\uff22\uff2c\uff25\uff24"}
	base := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	rows := make([]*SharedDataPoolRow, 0, len(statuses))
	var wantActive []string
	for i, status := range statuses {
		id := fmt.Sprintf("row-%02d", i)
		rows = append(rows, &SharedDataPoolRow{ID: id, PoolID: pool.ID, Data: map[string]string{"n": id}, Status: status, CreatedAt: base.Add(time.Duration(i) * time.Second), UpdatedAt: base})
		if IsActiveDataPoolRowStatus(status) {
			wantActive = append(wantActive, id)
		}
	}
	if err := store.BulkReplaceDataPoolRows(pool.ID, rows, true); err != nil {
		t.Fatal(err)
	}
	// BulkReplace stores a blank status as "active".
	if len(wantActive) != 5 {
		t.Fatalf("fixture has %d active rows, want 5", len(wantActive))
	}

	// The plain pager (replay on a store that cannot filter, export) pages
	// every row in the same order.
	var all []string
	afterKey, afterID := "", ""
	for {
		page, nextKey, err := store.ListDataPoolRowsPageAfter(pool.ID, afterKey, afterID, 3)
		if err != nil {
			t.Fatalf("ListDataPoolRowsPageAfter: %v", err)
		}
		for _, row := range page {
			all = append(all, row.ID)
		}
		if len(page) < 3 {
			break
		}
		afterKey, afterID = nextKey, page[len(page)-1].ID
	}
	if len(all) != len(statuses) || all[0] != "row-00" || all[len(all)-1] != fmt.Sprintf("row-%02d", len(statuses)-1) {
		t.Fatalf("pages = %v", all)
	}
	var paged []string
	scanned := 0
	afterKey, afterID = "", ""
	for {
		page, err := store.ListActiveDataPoolRowsPageAfter(pool.ID, afterKey, afterID, 2)
		if err != nil {
			t.Fatalf("ListActiveDataPoolRowsPageAfter: %v", err)
		}
		for _, row := range page.Rows {
			if !IsActiveDataPoolRowStatus(row.Status) {
				t.Fatalf("paged an inactive row %s (%q)", row.ID, row.Status)
			}
			paged = append(paged, row.ID)
		}
		scanned += page.Scanned
		if page.Scanned < 2 {
			break
		}
		afterKey, afterID = page.NextKey, page.NextID
	}
	// The database skips the plainly inactive rows unread; it returns only
	// the active ones and those whose status it cannot judge.
	if scanned != len(wantActive)+5 {
		t.Fatalf("scanned %d rows, want %d", scanned, len(wantActive)+5)
	}
	if fmt.Sprint(paged) != fmt.Sprint(wantActive) {
		t.Fatalf("active pages = %v, want %v", paged, wantActive)
	}
	if count, err := store.CountActiveDataPoolRows(pool.ID); err != nil || count != len(wantActive) {
		t.Fatalf("CountActiveDataPoolRows = %d, %v; want %d", count, err, len(wantActive))
	}
	if count, err := store.CountActiveDataPoolRows("missing-pool"); err != nil || count != 0 {
		t.Fatalf("missing pool count = %d, %v", count, err)
	}
	// A live table seeded from the data pool takes the same rows.
	for _, status := range statuses {
		if liveSeedRowActive(status) != IsActiveDataPoolRowStatus(status) {
			t.Fatalf("a live table seed and a run disagree on status %q", status)
		}
	}

	listed, err := store.ListDataPoolRows(pool.ID)
	if err != nil {
		t.Fatal(err)
	}
	fromRows, err := DataPoolRowsRevisionOf(listed)
	if err != nil {
		t.Fatal(err)
	}
	stored, count, err := store.DataPoolRowsRevision(pool.ID)
	if err != nil || count != len(statuses) || fromRows != stored {
		t.Fatalf("revision of the listed rows = %q, DataPoolRowsRevision = %q (%d rows, %v)", fromRows, stored, count, err)
	}
}
