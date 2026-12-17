package storage

import (
	"context"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

func TestDataPoolRowMatches(t *testing.T) {
	cases := []struct {
		name   string
		data   map[string]string
		search string
		want   bool
	}{
		{"empty search keeps every row", map[string]string{"a": "x"}, "", true},
		{"value substring, case ignored", map[string]string{"city": "Berlin"}, "BERL", true},
		{"non-ASCII case folds", map[string]string{"fruit": "ÄPFEL"}, "äpf", true},
		{"key only is no match", map[string]string{"customer": "x"}, "custom", false},
		{"inner whitespace is literal", map[string]string{"name": "Ada  Lovelace"}, "ada lovelace", false},
		{"no wildcards", map[string]string{"code": "a1b"}, "a%b", false},
		{"any value matches", map[string]string{"a": "one", "b": "two"}, "wo", true},
		{"no value matches", map[string]string{"a": "one"}, "three", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := dataPoolRowMatches(tc.data, strings.ToLower(tc.search)); got != tc.want {
				t.Fatalf("dataPoolRowMatches(%v, %q) = %v, want %v", tc.data, tc.search, got, tc.want)
			}
		})
	}
}

func TestDataPoolRowOrder(t *testing.T) {
	values := []string{"banana", "10", "", "Apple", "2", "  ", "007", "apple", "7", "NaN", "Inf", "0x10", "-1.5", "1e3"}
	order := func(descending bool) []string {
		keys := make([]dataPoolRowSortKey, len(values))
		for i, value := range values {
			keys[i] = newDataPoolRowSortKey(value, i)
		}
		sort.Slice(keys, func(i, j int) bool { return dataPoolRowSortsBefore(keys[i], keys[j], descending) })
		out := make([]string, len(keys))
		for i, key := range keys {
			out[i] = key.raw
		}
		return out
	}
	// Numbers by value (007 and 7 tie and keep stored order), then text by
	// lower-cased form then raw bytes (Apple before apple), then blanks in
	// stored order. NaN, Inf and hex are text.
	wantAsc := []string{"-1.5", "2", "007", "7", "10", "1e3", "0x10", "Apple", "apple", "banana", "Inf", "NaN", "", "  "}
	if got := order(false); strings.Join(got, "|") != strings.Join(wantAsc, "|") {
		t.Fatalf("ascending = %q\nwant        %q", got, wantAsc)
	}
	// Descending reverses numbers and text; ties and blanks keep stored order.
	wantDesc := []string{"NaN", "Inf", "banana", "apple", "Apple", "0x10", "1e3", "10", "007", "7", "2", "-1.5", "", "  "}
	if got := order(true); strings.Join(got, "|") != strings.Join(wantDesc, "|") {
		t.Fatalf("descending = %q\nwant         %q", got, wantDesc)
	}
}

// Numbers past float64 precision (long account numbers) still sort by
// value; ties of equal value, and exponent forms, keep stored order.
func TestDataPoolRowOrderExactBigNumbers(t *testing.T) {
	values := []string{"9007199254740993", "9007199254740992", "1234567890123456789", "1234567890123456788", "007", "7", "1e-999999999", "0"}
	keys := make([]dataPoolRowSortKey, len(values))
	for i, value := range values {
		keys[i] = newDataPoolRowSortKey(value, i)
	}
	sort.Slice(keys, func(i, j int) bool { return dataPoolRowSortsBefore(keys[i], keys[j], false) })
	got := make([]string, len(keys))
	for i, key := range keys {
		got[i] = key.raw
	}
	want := []string{"1e-999999999", "0", "007", "7", "9007199254740992", "9007199254740993", "1234567890123456788", "1234567890123456789"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("order = %q\nwant    %q", got, want)
	}
}

func TestDataPoolRowValueLegacyPaddedKeys(t *testing.T) {
	data := map[string]string{" city ": "padded", "city  ": "later"}
	if got := DataPoolRowValue(data, "city"); got != "padded" {
		t.Fatalf("DataPoolRowValue = %q, want the lexicographically first padded key's value", got)
	}
	data["city"] = "exact"
	if got := DataPoolRowValue(data, "city"); got != "exact" {
		t.Fatalf("DataPoolRowValue = %q, want the exact key's value", got)
	}
	if got := DataPoolRowValue(data, "missing"); got != "" {
		t.Fatalf("DataPoolRowValue(missing) = %q, want empty", got)
	}
}

func TestQueryDataPoolRows(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() { store.Close() })
	exerciseQueryDataPoolRows(t, store)
}

// exerciseQueryDataPoolRows covers search, sort, paging and the sort window;
// the Postgres test runs it as written, so both stores must answer alike.
func exerciseQueryDataPoolRows(t *testing.T, store *SQLiteStore) {
	t.Helper()
	previousBatch := dataPoolRowQueryBatch
	dataPoolRowQueryBatch = 4 // several keyset batches over a small pool
	t.Cleanup(func() { dataPoolRowQueryBatch = previousBatch })

	pool := &SharedDataPool{ID: "pool-row-query", Name: "Row query", ProjectID: DefaultProjectID}
	if err := store.SaveDataPool(pool); err != nil {
		t.Fatal(err)
	}
	type fixture struct{ city, amount, status string }
	fixtures := []fixture{
		{"Berlin", "10", "active"},
		{"amsterdam", "2", "disabled"},
		{"Zürich", "", "active"},
		{"Bern", "007", "active"},
		{"berlin", "7", "consumed"},
		{"Austin", "-3", "active"},
		{"ÅLESUND", "n/a", "active"},
		{"Boston", "1e2", "active"},
		{"Brno", "  ", "active"},
		{"Basel", "10", "active"},
	}
	base := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)
	rows := make([]*SharedDataPoolRow, 0, len(fixtures)+1)
	for i, f := range fixtures {
		data := map[string]string{"city": f.city}
		if f.amount != "" {
			data["amount"] = f.amount
		}
		rows = append(rows, &SharedDataPoolRow{ID: fmt.Sprintf("row-%02d", i), PoolID: pool.ID, Data: data, Status: f.status, CreatedAt: base.Add(time.Duration(i) * time.Second), UpdatedAt: base})
	}
	// A legacy row whose key carries padding still sorts by its value.
	rows = append(rows, &SharedDataPoolRow{ID: "row-10", PoolID: pool.ID, Data: map[string]string{" city ": "Bremen", " amount": "5"}, Status: "active", CreatedAt: base.Add(10 * time.Second), UpdatedAt: base})
	if err := store.BulkReplaceDataPoolRows(pool.ID, rows, true); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	ids := func(rows []*SharedDataPoolRow) string {
		out := make([]string, len(rows))
		for i, row := range rows {
			out[i] = row.ID
		}
		return strings.Join(out, ",")
	}

	// Search pages concatenate to the full match set, in stored order.
	var paged []*SharedDataPoolRow
	for offset := 0; ; offset += 2 {
		page, err := store.QueryDataPoolRows(ctx, pool.ID, DataPoolRowQuery{Search: "B", Limit: 2, Offset: offset})
		if err != nil {
			t.Fatalf("search page at %d: %v", offset, err)
		}
		if page.Matched != 7 || page.Scanned != 11 {
			t.Fatalf("search page at %d: matched=%d scanned=%d, want 7 and 11", offset, page.Matched, page.Scanned)
		}
		paged = append(paged, page.Rows...)
		if len(page.Rows) < 2 {
			break
		}
	}
	if got, want := ids(paged), "row-00,row-03,row-04,row-07,row-08,row-09,row-10"; got != want {
		t.Fatalf("search pages = %s, want %s", got, want)
	}
	// Status is never searched; non-ASCII case folds.
	if result, err := store.QueryDataPoolRows(ctx, pool.ID, DataPoolRowQuery{Search: "consumed", Limit: 10}); err != nil || result.Matched != 0 {
		t.Fatalf("status search matched=%d err=%v, want 0", result.Matched, err)
	}
	if result, err := store.QueryDataPoolRows(ctx, pool.ID, DataPoolRowQuery{Search: "ålesund", Limit: 10}); err != nil || ids(result.Rows) != "row-06" {
		t.Fatalf("non-ASCII search = %s err=%v, want row-06", ids(result.Rows), err)
	}

	// Sort by amount: numbers, text, then blank or missing; ties keep stored order.
	asc, err := store.QueryDataPoolRows(ctx, pool.ID, DataPoolRowQuery{SortColumn: "amount", Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := ids(asc.Rows), "row-05,row-01,row-10,row-03,row-04,row-00,row-09,row-07,row-06,row-02,row-08"; got != want {
		t.Fatalf("ascending = %s\nwant        %s", got, want)
	}
	if !asc.SortColumnSeen || asc.Matched != 11 {
		t.Fatalf("ascending seen=%v matched=%d, want true and 11", asc.SortColumnSeen, asc.Matched)
	}
	desc, err := store.QueryDataPoolRows(ctx, pool.ID, DataPoolRowQuery{SortColumn: "amount", Descending: true, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := ids(desc.Rows), "row-06,row-07,row-00,row-09,row-03,row-04,row-10,row-01,row-05,row-02,row-08"; got != want {
		t.Fatalf("descending = %s\nwant         %s", got, want)
	}
	// A sorted window pages the same order, page by page.
	var sortedPaged []*SharedDataPoolRow
	for offset := 0; offset < 11; offset += 3 {
		page, err := store.QueryDataPoolRows(ctx, pool.ID, DataPoolRowQuery{SortColumn: "amount", Limit: 3, Offset: offset})
		if err != nil {
			t.Fatal(err)
		}
		sortedPaged = append(sortedPaged, page.Rows...)
	}
	if ids(sortedPaged) != ids(asc.Rows) {
		t.Fatalf("sorted pages = %s, want %s", ids(sortedPaged), ids(asc.Rows))
	}
	// Text sort folds case and keeps raw bytes as the tie break; search and sort combine.
	cities, err := store.QueryDataPoolRows(ctx, pool.ID, DataPoolRowQuery{Search: "ber", SortColumn: "city", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := ids(cities.Rows), "row-00,row-04,row-03"; got != want {
		t.Fatalf("search+sort = %s, want %s", got, want)
	}
	// A column no row carries is reported as unseen.
	if unknown, err := store.QueryDataPoolRows(ctx, pool.ID, DataPoolRowQuery{SortColumn: "nope", Limit: 10}); err != nil || unknown.SortColumnSeen {
		t.Fatalf("unknown column seen=%v err=%v, want false", unknown.SortColumnSeen, err)
	}
	// Limit 0 still counts.
	if counted, err := store.QueryDataPoolRows(ctx, pool.ID, DataPoolRowQuery{Search: "b", SortColumn: "city"}); err != nil || counted.Matched != 7 || len(counted.Rows) != 0 {
		t.Fatalf("limit 0 matched=%d rows=%d err=%v", counted.Matched, len(counted.Rows), err)
	}
	// The sort window.
	if _, err := store.QueryDataPoolRows(ctx, pool.ID, DataPoolRowQuery{SortColumn: "city", Offset: MaxDataPoolRowSortWindow, Limit: 1}); !errors.Is(err, ErrDataPoolRowSortWindow) {
		t.Fatalf("window error = %v, want ErrDataPoolRowSortWindow", err)
	}
	if _, err := store.QueryDataPoolRows(ctx, pool.ID, DataPoolRowQuery{SortColumn: "city", Offset: MaxDataPoolRowSortWindow - 1, Limit: 1}); err != nil {
		t.Fatalf("last row of the window: %v", err)
	}
	// A page reaching past the window is cut short, not refused.
	if _, err := store.QueryDataPoolRows(ctx, pool.ID, DataPoolRowQuery{SortColumn: "city", Offset: MaxDataPoolRowSortWindow - 2, Limit: 100}); err != nil {
		t.Fatalf("page across the window end: %v", err)
	}
	// An offset that would overflow offset+limit is outside the window, not a crash.
	if _, err := store.QueryDataPoolRows(ctx, pool.ID, DataPoolRowQuery{SortColumn: "city", Offset: math.MaxInt - 5, Limit: 100}); !errors.Is(err, ErrDataPoolRowSortWindow) {
		t.Fatalf("overflowing offset err = %v, want ErrDataPoolRowSortWindow", err)
	}
	// An unknown pool returns no rows and no error.
	if missing, err := store.QueryDataPoolRows(ctx, "pool-missing", DataPoolRowQuery{Search: "x", Limit: 5}); err != nil || missing.Scanned != 0 || len(missing.Rows) != 0 {
		t.Fatalf("missing pool scanned=%d err=%v", missing.Scanned, err)
	}
	// Rows sharing a timestamp across batch boundaries (the id breaks the
	// tie) and sub-second timestamps are each read once, in stored order.
	tied := &SharedDataPool{ID: "pool-row-query-ties", Name: "Ties", ProjectID: DefaultProjectID}
	if err := store.SaveDataPool(tied); err != nil {
		t.Fatal(err)
	}
	// Inserted directly: the row writers restamp CreatedAt so rows never tie.
	for i := 0; i < 11; i++ {
		created := base.Add(time.Duration(i/3) * 1234567 * time.Nanosecond).Truncate(time.Microsecond)
		if _, err := store.db.Exec(`INSERT INTO shared_data_pool_rows (id, pool_id, data_json, status, version, created_at, updated_at)
			VALUES (?, ?, ?, 'active', 1, ?, ?)`, fmt.Sprintf("tie-%02d", 10-i), tied.ID, `{"v":"same"}`, created, created); err != nil {
			t.Fatalf("insert tied row %d: %v", i, err)
		}
	}
	storedTies, err := store.ListDataPoolRows(tied.ID)
	if err != nil {
		t.Fatal(err)
	}
	distinct := map[int64]bool{}
	for _, row := range storedTies {
		distinct[row.CreatedAt.UnixMicro()] = true
	}
	if len(storedTies) != 11 || len(distinct) != 4 {
		t.Fatalf("tie fixture stored %d rows with %d distinct timestamps, want 11 rows sharing 4", len(storedTies), len(distinct))
	}
	assertQueryReadsStoredOrder(t, store, tied.ID, 2)

	// A cancelled context stops the scan.
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := store.QueryDataPoolRows(cancelled, pool.ID, DataPoolRowQuery{Search: "x", Limit: 5}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled scan err = %v, want context.Canceled", err)
	}
}

// BenchmarkQueryDataPoolRows measures one searched and one sorted page over a
// 200,000-row, 5-column pool: each reads the whole pool.
func BenchmarkQueryDataPoolRows(b *testing.B) {
	store, err := NewSQLiteStore(filepath.Join(b.TempDir(), "apexload.db"))
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { store.Close() })
	pool := &SharedDataPool{ID: "pool-row-query-bench", Name: "Bench", ProjectID: DefaultProjectID}
	if err := store.SaveDataPool(pool); err != nil {
		b.Fatal(err)
	}
	const total = 200000
	base := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
	rows := make([]*SharedDataPoolRow, 0, total)
	for i := 0; i < total; i++ {
		rows = append(rows, &SharedDataPoolRow{
			ID: fmt.Sprintf("row-%07d", i), PoolID: pool.ID, CreatedAt: base.Add(time.Duration(i) * time.Millisecond), UpdatedAt: base,
			Data: map[string]string{
				"customer": fmt.Sprintf("Customer %d", i), "email": fmt.Sprintf("user%d@example.test", i),
				"amount": fmt.Sprintf("%d.%02d", (i*7919)%100000, i%100), "region": []string{"north", "south", "east", "west"}[i%4],
				"note": fmt.Sprintf("order %d", total-i),
			},
		})
	}
	if err := store.BulkReplaceDataPoolRows(pool.ID, rows, true); err != nil {
		b.Fatal(err)
	}
	ctx := context.Background()
	b.Run("search", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			if _, err := store.QueryDataPoolRows(ctx, pool.ID, DataPoolRowQuery{Search: "user1999", Limit: 100}); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("sort", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			if _, err := store.QueryDataPoolRows(ctx, pool.ID, DataPoolRowQuery{SortColumn: "amount", Descending: true, Offset: 9900, Limit: 100}); err != nil {
				b.Fatal(err)
			}
		}
	})
}

// assertQueryReadsStoredOrder checks that an unfiltered query, and a sort on
// a column every row holds equally, return the pool exactly in stored order
// when scanned in batches of the given size.
func assertQueryReadsStoredOrder(t *testing.T, store *SQLiteStore, poolID string, batch int) {
	t.Helper()
	previousBatch := dataPoolRowQueryBatch
	dataPoolRowQueryBatch = batch
	defer func() { dataPoolRowQueryBatch = previousBatch }()
	stored, err := store.ListDataPoolRows(poolID)
	if err != nil {
		t.Fatal(err)
	}
	want := make([]string, len(stored))
	for i, row := range stored {
		want[i] = row.ID
	}
	for _, q := range []DataPoolRowQuery{{Limit: 1000}, {SortColumn: "v", Limit: 1000}, {SortColumn: "v", Descending: true, Limit: 1000}} {
		result, err := store.QueryDataPoolRows(context.Background(), poolID, q)
		if err != nil {
			t.Fatal(err)
		}
		got := make([]string, len(result.Rows))
		for i, row := range result.Rows {
			got[i] = row.ID
		}
		if strings.Join(got, ",") != strings.Join(want, ",") || result.Scanned != len(stored) {
			t.Fatalf("query %+v read %v (scanned %d), want stored order %v", q, got, result.Scanned, want)
		}
	}
}

// Legacy SQLite rows carry Go monotonic-clock suffixes in their stored
// created_at text; the batched scan compares stored text with stored text, so
// it reads them, and ties between them, once each in stored order.
func TestQueryDataPoolRowsLegacyMonotonicTimestamps(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()
	pool := &SharedDataPool{ID: "pool-row-query-legacy", Name: "Legacy", ProjectID: DefaultProjectID}
	if err := store.SaveDataPool(pool); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 13; i++ {
		id := fmt.Sprintf("legacy-%02d", 12-i)
		created := fmt.Sprintf("2026-05-11 17:18:41.%06d -0400 EDT m=+549.%09d", i/2, 100000000+i/2)
		if _, err := store.db.Exec(`INSERT INTO shared_data_pool_rows (id, pool_id, data_json, status, version, created_at, updated_at)
			VALUES (?, ?, ?, 'active', 1, ?, ?)`, id, pool.ID, `{"v":"same"}`, created, created); err != nil {
			t.Fatalf("raw insert %s: %v", id, err)
		}
	}
	appended := []*SharedDataPoolRow{{ID: "new-0", Data: map[string]string{"v": "same"}}, {ID: "new-1", Data: map[string]string{"v": "same"}}}
	if err := store.BulkReplaceDataPoolRows(pool.ID, appended, false); err != nil {
		t.Fatal(err)
	}
	assertQueryReadsStoredOrder(t, store, pool.ID, 3)
}

func TestQueryDataPoolRowsColumnFiltersSearchScopeAndFacets(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "facets.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	pool := &SharedDataPool{
		ID:        "pool-facets",
		Name:      "Facets",
		ProjectID: DefaultProjectID,
		Columns:   []string{"region", "tier", "note"},
	}
	if err := store.SaveDataPool(pool); err != nil {
		t.Fatal(err)
	}
	rows := []*SharedDataPoolRow{
		{ID: "r1", Data: map[string]string{"region": "east", "tier": "gold", "note": "east-vip"}},
		{ID: "r2", Data: map[string]string{"region": "west", "tier": "gold", "note": "west-std"}},
		{ID: "r3", Data: map[string]string{"region": "east", "tier": "silver", "note": ""}},
		{ID: "r4", Data: map[string]string{"region": "", "tier": "gold", "note": "missing-region"}},
		{ID: "r5", Data: map[string]string{"tier": "bronze", "note": "unset-region"}},
	}
	if err := store.BulkReplaceDataPoolRows(pool.ID, rows, true); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	// Scoped search on "note" matches "east-vip" but ignores region="east" on r3.
	scoped, err := store.QueryDataPoolRows(ctx, pool.ID, DataPoolRowQuery{
		Search:       "east",
		SearchColumn: "note",
		Limit:        50,
	})
	if err != nil {
		t.Fatal(err)
	}
	if scoped.Matched != 1 || len(scoped.Rows) != 1 || scoped.Rows[0].ID != "r1" {
		t.Fatalf("scoped search = matched %d rows %v, want [r1]", scoped.Matched, scoped.Rows)
	}

	// Multi-select column filter: region in [east, ""] AND tier in [gold, bronze]
	// Cross-column facets: region facet still lists "west" (because r2 matches tier=gold),
	// while tier facet only counts rows matching region in [east, ""].
	filtered, err := store.QueryDataPoolRows(ctx, pool.ID, DataPoolRowQuery{
		ColumnFilters: map[string][]string{
			"region": {"east", ""},
			"tier":   {"gold", "bronze"},
		},
		IncludeFacets: true,
		KnownColumns:  pool.Columns,
		Limit:         50,
	})
	if err != nil {
		t.Fatal(err)
	}
	if filtered.Matched != 3 || len(filtered.Rows) != 3 {
		t.Fatalf("filtered matched=%d len=%d, want 3 (r1, r4, r5)", filtered.Matched, len(filtered.Rows))
	}
	gotIDs := []string{filtered.Rows[0].ID, filtered.Rows[1].ID, filtered.Rows[2].ID}
	if strings.Join(gotIDs, ",") != "r1,r4,r5" {
		t.Fatalf("filtered IDs = %v, want [r1 r4 r5]", gotIDs)
	}
	regionFacet := filtered.Facets["region"].Values
	wantRegion := []DataPoolColumnValueCount{
		{Value: "east", Count: 1},
		{Value: "west", Count: 1},
		{Value: "", Count: 2},
	}
	if fmt.Sprintf("%+v", regionFacet) != fmt.Sprintf("%+v", wantRegion) {
		t.Fatalf("region facet = %+v, want %+v", regionFacet, wantRegion)
	}
	tierFacet := filtered.Facets["tier"].Values
	wantTier := []DataPoolColumnValueCount{
		{Value: "bronze", Count: 1},
		{Value: "gold", Count: 2},
		{Value: "silver", Count: 1},
	}
	if fmt.Sprintf("%+v", tierFacet) != fmt.Sprintf("%+v", wantTier) {
		t.Fatalf("tier facet = %+v, want %+v", tierFacet, wantTier)
	}
	noteFacet := filtered.Facets["note"].Values
	if len(noteFacet) != 3 || noteFacet[0] != (DataPoolColumnValueCount{Value: "east-vip", Count: 1}) {
		t.Fatalf("note facet = %+v", noteFacet)
	}

	// Whitespace-only values fold into (Blank) and facet lists cap at MaxDataPoolFacetValuesPerColumn.
	wsPool := &SharedDataPool{ID: "pool-facets-cap", Name: "Cap", Columns: []string{"k"}, ProjectID: DefaultProjectID}
	if err := store.SaveDataPool(wsPool); err != nil {
		t.Fatal(err)
	}
	capRows := make([]*SharedDataPoolRow, 0, MaxDataPoolFacetValuesPerColumn+6)
	capRows = append(capRows, &SharedDataPoolRow{ID: "ws-1", Data: map[string]string{"k": "   "}, Status: "active"})
	for i := 0; i < MaxDataPoolFacetValuesPerColumn+5; i++ {
		capRows = append(capRows, &SharedDataPoolRow{ID: fmt.Sprintf("cap-%03d", i), Data: map[string]string{"k": fmt.Sprintf("val-%03d", i)}, Status: "active"})
	}
	if err := store.BulkReplaceDataPoolRows(wsPool.ID, capRows, true); err != nil {
		t.Fatal(err)
	}
	capped, err := store.QueryDataPoolRows(ctx, wsPool.ID, DataPoolRowQuery{IncludeFacets: true, KnownColumns: wsPool.Columns, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	kFacet := capped.Facets["k"]
	if !kFacet.Truncated || len(kFacet.Values) != MaxDataPoolFacetValuesPerColumn {
		t.Fatalf("capped facet truncated=%v len=%d, want true and %d", kFacet.Truncated, len(kFacet.Values), MaxDataPoolFacetValuesPerColumn)
	}
	// Whitespace-only cells normalize to "" in both facets and ColumnFilters: {"k": [""]} queries.
	blankMatch, err := store.QueryDataPoolRows(ctx, wsPool.ID, DataPoolRowQuery{
		ColumnFilters: map[string][]string{"k": {""}},
		KnownColumns:  wsPool.Columns,
		Limit:         10,
	})
	if err != nil {
		t.Fatal(err)
	}
	if blankMatch.Matched != 1 || len(blankMatch.Rows) != 1 || blankMatch.Rows[0].ID != "ws-1" {
		t.Fatalf("blank filter query on whitespace cell got matched=%d rows=%+v, want [ws-1]", blankMatch.Matched, blankMatch.Rows)
	}
}
