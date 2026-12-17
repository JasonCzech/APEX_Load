package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

type dataPoolRowQueryPayload struct {
	Rows            []*storage.SharedDataPoolRow           `json:"rows"`
	Count           int                                    `json:"count"`
	Total           int                                    `json:"total"`
	UnfilteredTotal int                                    `json:"unfiltered_total"`
	Limit           int                                    `json:"limit"`
	Offset          int                                    `json:"offset"`
	Revision        string                                 `json:"revision"`
	HasMore         bool                                   `json:"has_more"`
	NextCursor      string                                 `json:"next_cursor"`
	Facets          map[string]storage.DataPoolColumnFacet `json:"facets"`
}

func (p dataPoolRowQueryPayload) ids() string {
	out := make([]string, len(p.Rows))
	for i, row := range p.Rows {
		out[i] = row.ID
	}
	return strings.Join(out, ",")
}

// newDataPoolRowQueryFixture stores a pool of cities with amounts, one row per
// second in stored order.
func newDataPoolRowQueryFixture(t *testing.T, projectID string) (*storage.SQLiteStore, *storage.SharedDataPool) {
	t.Helper()
	store, err := storage.NewSQLiteStore(t.TempDir() + "/apexload.db")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() { store.Close() })
	if projectID != storage.DefaultProjectID {
		if err := store.SaveProject(&storage.Project{ID: projectID, Name: projectID, CreatedAt: time.Now(), UpdatedAt: time.Now()}); err != nil {
			t.Fatalf("SaveProject: %v", err)
		}
	}
	pool := &storage.SharedDataPool{ID: "pool-row-query-api", Name: "Cities", ProjectID: projectID, Columns: []string{"city", "amount", "note"}}
	if err := store.SaveDataPool(pool); err != nil {
		t.Fatalf("SaveDataPool: %v", err)
	}
	base := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)
	cities := []struct{ city, amount string }{
		{"Berlin", "10"}, {"Amsterdam", "2"}, {"Bern", "7"}, {"Austin", "-3"}, {"Boston", "100"}, {"Basel", ""},
	}
	rows := make([]*storage.SharedDataPoolRow, 0, len(cities))
	for i, c := range cities {
		data := map[string]string{"city": c.city}
		if c.amount != "" {
			data["amount"] = c.amount
		}
		rows = append(rows, &storage.SharedDataPoolRow{ID: fmt.Sprintf("r%d", i), PoolID: pool.ID, Data: data, CreatedAt: base.Add(time.Duration(i) * time.Second), UpdatedAt: base})
	}
	if err := store.BulkReplaceDataPoolRows(pool.ID, rows, true); err != nil {
		t.Fatalf("BulkReplaceDataPoolRows: %v", err)
	}
	return store, pool
}

func getDataPoolRowQuery(t *testing.T, server *Server, path string) (*httptest.ResponseRecorder, dataPoolRowQueryPayload) {
	t.Helper()
	resp := httptest.NewRecorder()
	server.mux.ServeHTTP(resp, httptest.NewRequest(http.MethodGet, path, nil))
	var payload dataPoolRowQueryPayload
	if resp.Code == http.StatusOK {
		if err := json.Unmarshal(resp.Body.Bytes(), &payload); err != nil {
			t.Fatalf("decode %s: %v", path, err)
		}
	}
	return resp, payload
}

func TestDataPoolRowsSearchAndSort(t *testing.T) {
	store, pool := newDataPoolRowQueryFixture(t, storage.DefaultProjectID)
	server := NewServer(ServerConfig{Store: store})
	for _, route := range []string{"/api/v1/data-pools/" + pool.ID, "/api/v1/data-pools/" + pool.ID + "/rows"} {
		t.Run(route, func(t *testing.T) {
			resp, page := getDataPoolRowQuery(t, server, route+"?search=b&limit=2")
			if resp.Code != http.StatusOK {
				t.Fatalf("search status = %d body=%s", resp.Code, resp.Body.String())
			}
			// "b" is in Berlin, Bern, Boston and Basel; Amsterdam and Austin have none.
			if page.ids() != "r0,r2" || page.Total != 4 || page.UnfilteredTotal != 6 || !page.HasMore || page.Revision == "" || page.NextCursor != "" {
				t.Fatalf("first search page = %+v", page)
			}
			_, next := getDataPoolRowQuery(t, server, route+"?search=b&limit=2&offset=2&revision="+url.QueryEscape(page.Revision))
			if next.ids() != "r4,r5" || next.HasMore || next.Offset != 2 {
				t.Fatalf("second search page = %+v", next)
			}

			resp, sorted := getDataPoolRowQuery(t, server, route+"?sort=amount&order=DESC&limit=10")
			if resp.Code != http.StatusOK {
				t.Fatalf("sort status = %d body=%s", resp.Code, resp.Body.String())
			}
			// Numbers descending, then the row without an amount.
			if sorted.ids() != "r4,r0,r2,r1,r3,r5" || sorted.Total != 6 || sorted.UnfilteredTotal != 6 || sorted.HasMore {
				t.Fatalf("sorted page = %+v", sorted)
			}
			_, combined := getDataPoolRowQuery(t, server, route+"?search=%20B%20&sort=city&limit=10")
			if combined.ids() != "r5,r0,r2,r4" || combined.Total != 4 {
				t.Fatalf("search+sort page = %+v", combined)
			}
			// A column the pool lists sorts even when no row carries it (stored order).
			resp, listed := getDataPoolRowQuery(t, server, route+"?sort=note&limit=10")
			if resp.Code != http.StatusOK || listed.ids() != "r0,r1,r2,r3,r4,r5" {
				t.Fatalf("listed-column sort status=%d page=%+v body=%s", resp.Code, listed, resp.Body.String())
			}
			// Plain pages report unfiltered_total too.
			_, plain := getDataPoolRowQuery(t, server, route+"?limit=2")
			if plain.Total != 6 || plain.UnfilteredTotal != 6 {
				t.Fatalf("plain page = %+v", plain)
			}
		})
	}
}

func TestDataPoolRowsQueryRefusals(t *testing.T) {
	store, pool := newDataPoolRowQueryFixture(t, storage.DefaultProjectID)
	server := NewServer(ServerConfig{Store: store})
	cases := []struct {
		query  string
		status int
		text   string
	}{
		{"cursor=&search=b", http.StatusBadRequest, "cursor cannot be combined with search, sort, order or revision; use offset"},
		{"cursor=&order=asc", http.StatusBadRequest, "cursor cannot be combined"},
		{"cursor=&revision=1", http.StatusBadRequest, "cursor cannot be combined"},
		{"order=asc", http.StatusBadRequest, "order requires sort"},
		{"sort=city&order=up", http.StatusBadRequest, "order must be asc or desc"},
		{"search=" + strings.Repeat("é", 201), http.StatusBadRequest, "search is limited to 200 characters"},
		{"sort=missing", http.StatusBadRequest, `unknown sort column \"missing\"`},
		{"sort=city&offset=10000&limit=100", http.StatusBadRequest, "sorted rows can be paged up to row 10000; narrow the search"},
		// offset+limit would overflow: refused, never a crash.
		{"sort=city&offset=9223372036854775800", http.StatusBadRequest, "sorted rows can be paged up to row 10000"},
		{"search=b&revision=not-current", http.StatusConflict, "reload from the first page"},
		{"revision=not-current", http.StatusConflict, "reload from the first page"},
	}
	for _, route := range []string{"/api/v1/data-pools/" + pool.ID, "/api/v1/data-pools/" + pool.ID + "/rows"} {
		for _, tc := range cases {
			resp, _ := getDataPoolRowQuery(t, server, route+"?"+tc.query)
			if resp.Code != tc.status || !strings.Contains(resp.Body.String(), tc.text) {
				t.Errorf("GET %s?%s = %d %s, want %d containing %q", route, tc.query, resp.Code, resp.Body.String(), tc.status, tc.text)
			}
		}
	}
	// 200 characters, counted as characters rather than bytes, is accepted;
	// so is the last page of the sort window.
	for _, query := range []string{"search=" + strings.Repeat("é", 200), "sort=city&offset=9900&limit=100"} {
		if resp, _ := getDataPoolRowQuery(t, server, "/api/v1/data-pools/"+pool.ID+"/rows?"+query); resp.Code != http.StatusOK {
			t.Errorf("GET ?%s = %d %s, want 200", query, resp.Code, resp.Body.String())
		}
	}
	// A sorted page reaching past the window is cut short at its end, so a
	// page size that does not divide 10,000 still reads every row in it.
	if resp, page := getDataPoolRowQuery(t, server, "/api/v1/data-pools/"+pool.ID+"/rows?sort=city&offset=9990&limit=30"); resp.Code != http.StatusOK || page.Limit != 10 {
		t.Errorf("page across the window end = %d limit=%d %s, want 200 with limit 10", resp.Code, page.Limit, resp.Body.String())
	}
	// A sorted /rows read of a missing pool is 404.
	if resp, _ := getDataPoolRowQuery(t, server, "/api/v1/data-pools/missing/rows?sort=city"); resp.Code != http.StatusNotFound {
		t.Errorf("missing pool sort = %d %s, want 404", resp.Code, resp.Body.String())
	}
	if resp, _ := getDataPoolRowQuery(t, server, "/api/v1/data-pools/missing/rows?search=x"); resp.Code != http.StatusNotFound {
		t.Errorf("missing pool search = %d %s, want 404", resp.Code, resp.Body.String())
	}
	// A revision cannot name an unknown pool; without one the plain page is empty, as before.
	if resp, _ := getDataPoolRowQuery(t, server, "/api/v1/data-pools/missing/rows?revision=5"); resp.Code != http.StatusNotFound {
		t.Errorf("missing pool revision = %d %s, want 404", resp.Code, resp.Body.String())
	}
	if resp, page := getDataPoolRowQuery(t, server, "/api/v1/data-pools/missing/rows"); resp.Code != http.StatusOK || len(page.Rows) != 0 {
		t.Errorf("missing pool plain page = %d %s, want an empty 200", resp.Code, resp.Body.String())
	}
}

func TestDataPoolRowsQueryStaleRevision(t *testing.T) {
	store, pool := newDataPoolRowQueryFixture(t, storage.DefaultProjectID)
	server := NewServer(ServerConfig{Store: store})
	route := "/api/v1/data-pools/" + pool.ID + "/rows"
	_, first := getDataPoolRowQuery(t, server, route+"?search=b&limit=2")
	_, plainFirst := getDataPoolRowQuery(t, server, route+"?limit=2")
	if err := store.SaveDataPoolRow(&storage.SharedDataPoolRow{ID: "r-new", PoolID: pool.ID, Data: map[string]string{"city": "Bonn"}}); err != nil {
		t.Fatalf("SaveDataPoolRow: %v", err)
	}
	for _, path := range []string{
		route + "?search=b&limit=2&offset=2&revision=" + url.QueryEscape(first.Revision),
		route + "?limit=2&offset=2&revision=" + url.QueryEscape(plainFirst.Revision),
	} {
		if resp, _ := getDataPoolRowQuery(t, server, path); resp.Code != http.StatusConflict {
			t.Fatalf("GET %s = %d %s, want 409", path, resp.Code, resp.Body.String())
		}
	}
	// Reloading from the first page sees the new row.
	if _, fresh := getDataPoolRowQuery(t, server, route+"?search=b&limit=10"); fresh.Total != 5 || fresh.Revision == first.Revision {
		t.Fatalf("fresh page = %+v", fresh)
	}
}

// writingRowQueryStore writes a row while each of its first `writes` scans runs.
type writingRowQueryStore struct {
	SQLiteStore *storage.SQLiteStore
	poolID      string
	writes      int
	scans       int
}

func (s *writingRowQueryStore) QueryDataPoolRows(ctx context.Context, poolID string, q storage.DataPoolRowQuery) (storage.DataPoolRowQueryResult, error) {
	s.scans++
	if s.scans <= s.writes {
		if err := s.SQLiteStore.SaveDataPoolRow(&storage.SharedDataPoolRow{ID: fmt.Sprintf("during-scan-%d", s.scans), PoolID: s.poolID, Data: map[string]string{"city": "Bremen"}}); err != nil {
			return storage.DataPoolRowQueryResult{}, err
		}
	}
	return s.SQLiteStore.QueryDataPoolRows(ctx, poolID, q)
}

func TestDataPoolRowsQueryRetriesOnceAfterAConcurrentWrite(t *testing.T) {
	store, pool := newDataPoolRowQueryFixture(t, storage.DefaultProjectID)
	once := &writingRowQueryStore{SQLiteStore: store, poolID: pool.ID, writes: 1}
	server := NewServer(ServerConfig{Store: sqliteOverlay(once)})
	resp, page := getDataPoolRowQuery(t, server, "/api/v1/data-pools/"+pool.ID+"/rows?search=b&limit=10")
	if resp.Code != http.StatusOK || once.scans != 2 || page.Total != 5 || page.UnfilteredTotal != 7 {
		t.Fatalf("after one write: status=%d scans=%d page=%+v body=%s", resp.Code, once.scans, page, resp.Body.String())
	}

	always := &writingRowQueryStore{SQLiteStore: store, poolID: pool.ID, writes: 2}
	server = NewServer(ServerConfig{Store: sqliteOverlay(always)})
	resp, _ = getDataPoolRowQuery(t, server, "/api/v1/data-pools/"+pool.ID+"/rows?search=b&limit=10")
	if resp.Code != http.StatusConflict || always.scans != 2 {
		t.Fatalf("after writes on both scans: status=%d scans=%d body=%s, want 409 after 2 scans", resp.Code, always.scans, resp.Body.String())
	}
}

func TestDataPoolRowsQueryGate(t *testing.T) {
	store, pool := newDataPoolRowQueryFixture(t, storage.DefaultProjectID)
	server := NewServer(ServerConfig{Store: store})
	server.dataPoolRowQueryWait = 20 * time.Millisecond
	var releases []func()
	for i := 0; i < dataPoolRowQueryConcurrency; i++ {
		release, err := server.acquireDataPoolRowQuerySlot(context.Background())
		if err != nil {
			t.Fatalf("acquire slot %d: %v", i, err)
		}
		releases = append(releases, release)
	}
	resp, _ := getDataPoolRowQuery(t, server, "/api/v1/data-pools/"+pool.ID+"/rows?search=b")
	if resp.Code != http.StatusServiceUnavailable || resp.Header().Get("Retry-After") != "1" || !strings.Contains(resp.Body.String(), "data pool row search is busy; retry") {
		t.Fatalf("gated query = %d Retry-After=%q %s, want 503", resp.Code, resp.Header().Get("Retry-After"), resp.Body.String())
	}
	// Plain pages never wait for the gate.
	if resp, _ := getDataPoolRowQuery(t, server, "/api/v1/data-pools/"+pool.ID+"/rows?limit=2"); resp.Code != http.StatusOK {
		t.Fatalf("plain page while gated = %d", resp.Code)
	}
	releases[0]()
	if resp, _ := getDataPoolRowQuery(t, server, "/api/v1/data-pools/"+pool.ID+"/rows?search=b"); resp.Code != http.StatusOK {
		t.Fatalf("query after a slot freed = %d %s", resp.Code, resp.Body.String())
	}
	// A request cancelled while it waits gives its place up.
	refill, err := server.acquireDataPoolRowQuerySlot(context.Background())
	if err != nil {
		t.Fatalf("refill the gate: %v", err)
	}
	server.dataPoolRowQueryWait = time.Minute
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(20*time.Millisecond, cancel)
	if _, err := server.acquireDataPoolRowQuerySlot(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("acquire cancelled while waiting = %v, want context.Canceled", err)
	}
	// One already cancelled takes no slot even when one is free.
	refill()
	if _, err := server.acquireDataPoolRowQuerySlot(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("acquire with a cancelled context = %v, want context.Canceled", err)
	}
	releases[1]()
}

func TestDataPoolRowsQueryKeepsProjectAccess(t *testing.T) {
	store, pool := newDataPoolRowQueryFixture(t, "project-row-query")
	server := NewServer(ServerConfig{Store: store})
	enableTrustedHeaderAuth(t, server)
	for _, route := range []string{"/api/v1/data-pools/" + pool.ID, "/api/v1/data-pools/" + pool.ID + "/rows"} {
		for _, tc := range []struct {
			roles  string
			status int
		}{
			{"some-other-project=" + RoleViewer, http.StatusForbidden},
			{"project-row-query=" + RoleViewer, http.StatusOK},
		} {
			req := httptest.NewRequest(http.MethodGet, route+"?search=b&sort=city", nil)
			req.Header.Set("X-Auth-Request-User", "row-query-user")
			req.Header.Set("X-APEXLoad-Project-Roles", tc.roles)
			resp := httptest.NewRecorder()
			server.mux.ServeHTTP(resp, req)
			if resp.Code != tc.status {
				t.Errorf("GET %s as %s = %d %s, want %d", route, tc.roles, resp.Code, resp.Body.String(), tc.status)
			}
		}
	}
}

// writingPlainPageStore writes a row while each of its first `writes`
// unfiltered page reads runs.
type writingPlainPageStore struct {
	SQLiteStore *storage.SQLiteStore
	poolID      string
	writes      int
	reads       int
}

func (s *writingPlainPageStore) ListDataPoolRowsPage(poolID string, limit, offset int) ([]*storage.SharedDataPoolRow, error) {
	s.reads++
	rows, err := s.SQLiteStore.ListDataPoolRowsPage(poolID, limit, offset)
	if s.reads <= s.writes {
		if err := s.SQLiteStore.SaveDataPoolRow(&storage.SharedDataPoolRow{ID: fmt.Sprintf("during-page-%d", s.reads), PoolID: s.poolID, Data: map[string]string{"city": "Bonn"}}); err != nil {
			return nil, err
		}
	}
	return rows, err
}

func TestPlainDataPoolRowsPageRevisionBelongsToItsRows(t *testing.T) {
	store, pool := newDataPoolRowQueryFixture(t, storage.DefaultProjectID)
	for _, route := range []string{"/api/v1/data-pools/" + pool.ID, "/api/v1/data-pools/" + pool.ID + "/rows"} {
		t.Run(route, func(t *testing.T) {
			// A write while the first page is read: the page is read again,
			// and its revision is the current one.
			once := &writingPlainPageStore{SQLiteStore: store, poolID: pool.ID, writes: 1}
			server := NewServer(ServerConfig{Store: sqliteOverlay(once)})
			resp, page := getDataPoolRowQuery(t, server, route+"?limit=100")
			current, total, err := store.DataPoolRowsPageState(pool.ID)
			if err != nil {
				t.Fatal(err)
			}
			if resp.Code != http.StatusOK || once.reads != 2 || page.Revision != current || len(page.Rows) != total || page.Total != total {
				t.Fatalf("after one write: status=%d reads=%d revision=%q current=%q rows=%d total=%d", resp.Code, once.reads, page.Revision, current, len(page.Rows), total)
			}
			// Writes on both reads: the page is answered with no revision to fence on.
			always := &writingPlainPageStore{SQLiteStore: store, poolID: pool.ID, writes: 2}
			server = NewServer(ServerConfig{Store: sqliteOverlay(always)})
			resp, page = getDataPoolRowQuery(t, server, route+"?limit=100")
			if resp.Code != http.StatusOK || page.Revision != "" {
				t.Fatalf("after writes on both reads: status=%d revision=%q, want 200 with no revision", resp.Code, page.Revision)
			}
			// A fenced later page is refused instead.
			current, _, _ = store.DataPoolRowsPageState(pool.ID)
			fenced := &writingPlainPageStore{SQLiteStore: store, poolID: pool.ID, writes: 2}
			server = NewServer(ServerConfig{Store: sqliteOverlay(fenced)})
			if resp, _ := getDataPoolRowQuery(t, server, route+"?limit=2&offset=2&revision="+url.QueryEscape(current)); resp.Code != http.StatusConflict {
				t.Fatalf("fenced page during writes = %d %s, want 409", resp.Code, resp.Body.String())
			}
		})
	}
}

// deletingRowQueryStore deletes the pool while its scan runs.
type deletingRowQueryStore struct {
	SQLiteStore *storage.SQLiteStore
}

func (s *deletingRowQueryStore) QueryDataPoolRows(ctx context.Context, poolID string, q storage.DataPoolRowQuery) (storage.DataPoolRowQueryResult, error) {
	result, err := s.SQLiteStore.QueryDataPoolRows(ctx, poolID, q)
	if err != nil {
		return result, err
	}
	if err := s.SQLiteStore.DeleteDataPool(poolID); err != nil {
		return storage.DataPoolRowQueryResult{}, err
	}
	return result, nil
}

func TestDataPoolRowsQueryPoolDeletedDuringScanIsNotFound(t *testing.T) {
	store, pool := newDataPoolRowQueryFixture(t, storage.DefaultProjectID)
	server := NewServer(ServerConfig{Store: sqliteOverlay(&deletingRowQueryStore{SQLiteStore: store})})
	if resp, _ := getDataPoolRowQuery(t, server, "/api/v1/data-pools/"+pool.ID+"/rows?search=b"); resp.Code != http.StatusNotFound {
		t.Fatalf("pool deleted during the scan = %d %s, want 404", resp.Code, resp.Body.String())
	}
}

func TestDataPoolRowsQueryCancelledRequestWritesNothing(t *testing.T) {
	store, pool := newDataPoolRowQueryFixture(t, storage.DefaultProjectID)
	server := NewServer(ServerConfig{Store: store})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/data-pools/"+pool.ID+"/rows?search=b", nil).WithContext(ctx)
	resp := httptest.NewRecorder()
	server.mux.ServeHTTP(resp, req)
	if resp.Body.Len() != 0 || resp.Code >= http.StatusInternalServerError {
		t.Fatalf("cancelled search answered %d %q, want nothing written (the access log records 499)", resp.Code, resp.Body.String())
	}
}

// failingPageStateStore cannot read the data pool's page state.
type failingPageStateStore struct {
	SQLiteStore *storage.SQLiteStore
}

func (s *failingPageStateStore) DataPoolRowsPageState(string) (string, int, error) {
	return "", 0, fmt.Errorf("page state unavailable")
}

func TestPlainDataPoolRowsPageWithoutPageStateIsServedUnfenced(t *testing.T) {
	store, pool := newDataPoolRowQueryFixture(t, storage.DefaultProjectID)
	server := NewServer(ServerConfig{Store: sqliteOverlay(&failingPageStateStore{SQLiteStore: store})})
	resp, page := getDataPoolRowQuery(t, server, "/api/v1/data-pools/"+pool.ID+"/rows?limit=2")
	if resp.Code != http.StatusOK || page.Revision != "" || len(page.Rows) != 2 || page.Total != 6 {
		t.Fatalf("unfenced page = %d %+v, want 200 with no revision", resp.Code, page)
	}
	if resp, _ := getDataPoolRowQuery(t, server, "/api/v1/data-pools/"+pool.ID+"/rows?limit=2&revision=3"); resp.Code != http.StatusInternalServerError {
		t.Fatalf("fenced page without page state = %d, want 500", resp.Code)
	}
}

func TestDataPoolRowsSearchColumnFiltersAndFacets(t *testing.T) {
	store, pool := newDataPoolRowQueryFixture(t, storage.DefaultProjectID)
	server := NewServer(ServerConfig{Store: store})
	for _, route := range []string{"/api/v1/data-pools/" + pool.ID, "/api/v1/data-pools/" + pool.ID + "/rows"} {
		t.Run(route, func(t *testing.T) {
			// Scoped search on amount="10" keeps Berlin (10) and Boston (100), not Basel (blank).
			resp, page := getDataPoolRowQuery(t, server, route+"?search=10&search_column=amount&facets=true")
			if resp.Code != http.StatusOK || page.ids() != "r0,r4" {
				t.Fatalf("scoped search = %d %+v, want r0,r4", resp.Code, page)
			}
			if len(page.Facets["city"].Values) == 0 || len(page.Facets["amount"].Values) == 0 {
				t.Fatalf("expected facets when facets=true, got %+v", page.Facets)
			}

			// Multi-select column filter including blank ("") on amount.
			filterParam := url.QueryEscape(`{"amount":["2",""]}`)
			resp, filtered := getDataPoolRowQuery(t, server, route+"?filters="+filterParam+"&facets=true&sort=city&order=asc")
			if resp.Code != http.StatusOK || filtered.ids() != "r1,r5" || filtered.Total != 2 || filtered.UnfilteredTotal != 6 {
				t.Fatalf("filtered = %d %+v, want r1,r5", resp.Code, filtered)
			}

			// Malformed filters, invalid facets, and cursor+filters are rejected with 400.
			for _, bad := range []string{
				route + "?filters=not-json",
				route + "?facets=not-a-bool",
				route + "?cursor=&filters=" + filterParam,
				route + "?cursor=&facets=true",
			} {
				if badResp, _ := getDataPoolRowQuery(t, server, bad); badResp.Code != http.StatusBadRequest {
					t.Fatalf("GET %s = %d %s, want 400", bad, badResp.Code, badResp.Body.String())
				}
			}
		})
	}

	normalized, problem := normalizeColumnFilterMap(map[string][]string{"city": {"", "   ", "Berlin"}})
	if problem != "" || len(normalized["city"]) != 2 || normalized["city"][0] != "" || normalized["city"][1] != "Berlin" {
		t.Fatalf("normalizeColumnFilterMap = %#v (%q), want [\"\" Berlin]", normalized, problem)
	}
}
