package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

type dataPoolListBody struct {
	DataPools []struct {
		ID       string `json:"id"`
		RowCount *int64 `json:"row_count"`
	} `json:"data_pools"`
	Count int `json:"count"`
}

func listDataPoolsForTest(t *testing.T, server *Server, query string) dataPoolListBody {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/data-pools"+query, nil)
	resp := httptest.NewRecorder()
	server.mux.ServeHTTP(resp, req)
	if resp.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/data-pools%s status = %d body=%s", query, resp.Code, resp.Body.String())
	}
	var body dataPoolListBody
	if err := json.Unmarshal(resp.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode list: %v body=%s", err, resp.Body.String())
	}
	return body
}

func rowCountOf(t *testing.T, body dataPoolListBody, poolID string) int64 {
	t.Helper()
	for _, pool := range body.DataPools {
		if pool.ID == poolID {
			if pool.RowCount == nil {
				t.Fatalf("pool %s has no row_count", poolID)
			}
			return *pool.RowCount
		}
	}
	t.Fatalf("pool %s is not listed", poolID)
	return 0
}

// The list reports each pool's stored row count, every row included, and it
// follows row writes, bulk imports and deletes without a separate read.
func TestDataPoolListReportsStoredRowCount(t *testing.T) {
	store, err := storage.NewSQLiteStore(t.TempDir() + "/apexload.db")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()
	if err := store.SaveProject(&storage.Project{ID: "p-count", Name: "Count", CreatedAt: time.Now(), UpdatedAt: time.Now()}); err != nil {
		t.Fatalf("SaveProject: %v", err)
	}
	empty := &storage.SharedDataPool{ID: "pool-empty", Name: "Empty", ProjectID: "p-count"}
	filled := &storage.SharedDataPool{ID: "pool-filled", Name: "Filled", ProjectID: "p-count"}
	other := &storage.SharedDataPool{ID: "pool-other-project", Name: "Elsewhere", ProjectID: storage.DefaultProjectID}
	for _, pool := range []*storage.SharedDataPool{empty, filled, other} {
		if err := store.SaveDataPool(pool); err != nil {
			t.Fatalf("SaveDataPool(%s): %v", pool.ID, err)
		}
	}
	for _, row := range []*storage.SharedDataPoolRow{
		{ID: "row-a", PoolID: filled.ID, Data: map[string]string{"id": "a"}},
		{ID: "row-b", PoolID: filled.ID, Data: map[string]string{"id": "b"}, Status: "consumed"},
	} {
		if err := store.SaveDataPoolRow(row); err != nil {
			t.Fatalf("SaveDataPoolRow(%s): %v", row.ID, err)
		}
	}
	server := NewServer(ServerConfig{Store: store})

	body := listDataPoolsForTest(t, server, "?project_id=p-count")
	if body.Count != 2 || len(body.DataPools) != 2 {
		t.Fatalf("project list = %+v, want the two p-count pools", body)
	}
	if got := rowCountOf(t, body, empty.ID); got != 0 {
		t.Fatalf("empty pool row_count = %d, want 0", got)
	}
	// A row a run skips still counts: the list matches the editor's total.
	if got := rowCountOf(t, body, filled.ID); got != 2 {
		t.Fatalf("filled pool row_count = %d, want 2", got)
	}

	if err := store.BulkReplaceDataPoolRows(empty.ID, []*storage.SharedDataPoolRow{
		{ID: "bulk-1", PoolID: empty.ID, Data: map[string]string{"id": "1"}},
		{ID: "bulk-2", PoolID: empty.ID, Data: map[string]string{"id": "2"}},
		{ID: "bulk-3", PoolID: empty.ID, Data: map[string]string{"id": "3"}},
	}, false); err != nil {
		t.Fatalf("BulkReplaceDataPoolRows: %v", err)
	}
	if err := store.DeleteDataPoolRow("row-a"); err != nil {
		t.Fatalf("DeleteDataPoolRow: %v", err)
	}
	body = listDataPoolsForTest(t, server, "?project_id=p-count")
	if got := rowCountOf(t, body, empty.ID); got != 3 {
		t.Fatalf("row_count after import = %d, want 3", got)
	}
	if got := rowCountOf(t, body, filled.ID); got != 1 {
		t.Fatalf("row_count after delete = %d, want 1", got)
	}

	// Without a project the list still spans every project, as before.
	all := listDataPoolsForTest(t, server, "")
	if all.Count != 3 {
		t.Fatalf("unscoped list count = %d, want 3", all.Count)
	}
	if got := rowCountOf(t, all, other.ID); got != 0 {
		t.Fatalf("other project's pool row_count = %d, want 0", got)
	}
}

// A count sent on create is not stored: the list reports the real zero. (The
// create response is the pool model, which has no row count field at all.)
func TestDataPoolCreateIgnoresClientRowCount(t *testing.T) {
	store, err := storage.NewSQLiteStore(t.TempDir() + "/apexload.db")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()
	server := NewServer(ServerConfig{Store: store})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/data-pools", bytes.NewBufferString(`{"name":"Forged","row_count":999}`))
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	server.mux.ServeHTTP(resp, req)
	if resp.Code != http.StatusCreated && resp.Code != http.StatusOK {
		t.Fatalf("create status = %d body=%s", resp.Code, resp.Body.String())
	}
	var created map[string]any
	if err := json.Unmarshal(resp.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode create: %v", err)
	}
	if _, present := created["row_count"]; present {
		t.Fatalf("create echoed row_count: %s", resp.Body.String())
	}
	id, _ := created["id"].(string)
	if got := rowCountOf(t, listDataPoolsForTest(t, server, ""), id); got != 0 {
		t.Fatalf("created pool row_count = %d, want 0", got)
	}
}
