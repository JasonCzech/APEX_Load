package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jasonczech/apexload/pkg/livetable"
	"github.com/jasonczech/apexload/pkg/storage"
)

func saveProjectTableAsPool(t *testing.T, server *Server, d *storage.ProjectLiveTableDefinition, role, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/projects/"+d.ProjectID+"/live-tables/"+d.ID+"/save-as-pool", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Auth-Request-User", "pool-saver")
	req.Header.Set("X-APEXLoad-Project-Roles", role)
	response := httptest.NewRecorder()
	server.mux.ServeHTTP(response, req)
	return response
}

// A save copies the instance's rows into a new pool, leaves the table as it
// was, and answers a retry of the same request with the same pool.
func TestProjectLiveTableSaveAsPoolCopiesRowsOnceAndReplays(t *testing.T) {
	server, store, d := newProjectOperatorServer(t)
	svc := server.runner.projectLiveTableService()
	for index, value := range []string{"first", "second", ""} {
		input := projectOperatorInput(d.CurrentInstanceID)
		input.ExpectedRevision = fmt.Sprint(index)
		input.Values = map[string]string{"value": value}
		if _, err := svc.ExecuteOperator(context.Background(), d.ProjectID, d.ID, "seed-operator", input, projectOperatorAudit(d, "seed-operator")); err != nil {
			t.Fatal(err)
		}
	}
	enableTrustedHeaderAuth(t, server)
	key := uuid.NewString()
	body := `{"idempotency_key":"` + key + `","expected_instance_id":"` + d.CurrentInstanceID + `","output_pool_name":"  Saved work  "}`

	// A viewer may read the table but not create a pool from it.
	if response := saveProjectTableAsPool(t, server, d, d.ProjectID+"="+RoleViewer, body); response.Code != http.StatusForbidden {
		t.Fatalf("viewer save = %d %s, want 403", response.Code, response.Body.String())
	}

	response := saveProjectTableAsPool(t, server, d, d.ProjectID+"="+RoleEditor, body)
	if response.Code != http.StatusCreated {
		t.Fatalf("save = %d %s, want 201", response.Code, response.Body.String())
	}
	var saved ProjectLiveTableSaveAsPoolResponse
	if err := json.Unmarshal(response.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}
	if saved.Replayed || saved.RowCount != 3 || saved.Revision != "3" || saved.DataPool == nil || saved.DataPool.Name != "Saved work" || saved.DataPool.ProjectID != d.ProjectID {
		t.Fatalf("saved = %+v", saved)
	}
	if saved.DataPool.ID != projectTableSnapshotPoolID(d.ID, d.CurrentInstanceID, key) {
		t.Fatalf("pool id = %s, want the id derived from the request identity", saved.DataPool.ID)
	}
	rows, err := store.ListDataPoolRows(saved.DataPool.ID)
	if err != nil {
		t.Fatal(err)
	}
	values := map[string]bool{}
	for _, row := range rows {
		values[row.Data["value"]] = true
		// Stored as an ordinary active row runs read.
		if row.Status != "active" {
			t.Fatalf("row status = %q, want active", row.Status)
		}
	}
	// An explicit empty string is a present empty cell, and is kept.
	if len(rows) != 3 || !values["first"] || !values["second"] || !values[""] {
		t.Fatalf("pool rows = %+v", rows)
	}
	if len(saved.DataPool.Columns) != 1 || saved.DataPool.Columns[0] != "value" {
		t.Fatalf("pool columns = %v", saved.DataPool.Columns)
	}

	// The table is unchanged.
	if err := svc.WithInspection(context.Background(), d.ProjectID, d.ID, d.CurrentInstanceID, func(_ context.Context, core *livetable.Table) error {
		if stats := core.Stats(); stats.Revision != 3 || stats.Counts.Available != 3 {
			t.Fatalf("table after save = revision %d, available %d", stats.Revision, stats.Counts.Available)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// The same request again answers from the pool it made, even after the table moved on.
	more := projectOperatorInput(d.CurrentInstanceID)
	more.ExpectedRevision = "3"
	if _, err := svc.ExecuteOperator(context.Background(), d.ProjectID, d.ID, "seed-operator", more, projectOperatorAudit(d, "seed-operator")); err != nil {
		t.Fatal(err)
	}
	replay := saveProjectTableAsPool(t, server, d, d.ProjectID+"="+RoleEditor, body)
	if replay.Code != http.StatusOK {
		t.Fatalf("replay = %d %s, want 200", replay.Code, replay.Body.String())
	}
	var replayed ProjectLiveTableSaveAsPoolResponse
	if err := json.Unmarshal(replay.Body.Bytes(), &replayed); err != nil {
		t.Fatal(err)
	}
	if !replayed.Replayed || replayed.DataPool.ID != saved.DataPool.ID || replayed.RowCount != 3 {
		t.Fatalf("replay = %+v", replayed)
	}
	pools, err := store.ListDataPoolsForProject(false, d.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	if len(pools) != 1 {
		t.Fatalf("pools after replay = %d, want 1", len(pools))
	}

	// The same key with other options is refused, not silently answered.
	other := strings.Replace(body, "Saved work", "Other name", 1)
	if response := saveProjectTableAsPool(t, server, d, d.ProjectID+"="+RoleEditor, other); response.Code != http.StatusConflict {
		t.Fatalf("reused key = %d %s, want 409", response.Code, response.Body.String())
	}
}

func TestProjectLiveTableSaveAsPoolRejectsMalformedRequests(t *testing.T) {
	server, _, d := newProjectOperatorServer(t)
	enableTrustedHeaderAuth(t, server)
	for name, body := range map[string]string{
		"missing key":       `{"expected_instance_id":"` + d.CurrentInstanceID + `","output_pool_name":"x"}`,
		"non-canonical key": `{"idempotency_key":"` + strings.ToUpper(uuid.NewString()) + `","expected_instance_id":"` + d.CurrentInstanceID + `","output_pool_name":"x"}`,
		"nil key":           `{"idempotency_key":"00000000-0000-0000-0000-000000000000","expected_instance_id":"` + d.CurrentInstanceID + `","output_pool_name":"x"}`,
		"blank name":        `{"idempotency_key":"` + uuid.NewString() + `","expected_instance_id":"` + d.CurrentInstanceID + `","output_pool_name":"   "}`,
		"long name":         `{"idempotency_key":"` + uuid.NewString() + `","expected_instance_id":"` + d.CurrentInstanceID + `","output_pool_name":"` + strings.Repeat("n", 257) + `"}`,
		"missing instance":  `{"idempotency_key":"` + uuid.NewString() + `","output_pool_name":"x"}`,
		"unknown field":     `{"idempotency_key":"` + uuid.NewString() + `","expected_instance_id":"` + d.CurrentInstanceID + `","output_pool_name":"x","rows":[]}`,
	} {
		t.Run(name, func(t *testing.T) {
			if response := saveProjectTableAsPool(t, server, d, d.ProjectID+"="+RoleEditor, body); response.Code != http.StatusBadRequest {
				t.Fatalf("%s = %d %s, want 400", name, response.Code, response.Body.String())
			}
		})
	}
	// A stale instance identity is not redirected to the current instance.
	stale := `{"idempotency_key":"` + uuid.NewString() + `","expected_instance_id":"project-instance-gone","output_pool_name":"x"}`
	response := saveProjectTableAsPool(t, server, d, d.ProjectID+"="+RoleEditor, stale)
	if response.Code != http.StatusNotFound && response.Code != http.StatusConflict {
		t.Fatalf("stale instance = %d %s, want 404 or 409", response.Code, response.Body.String())
	}
	// A stale instance is not "the table kept changing": it is not read again and again.
	if strings.Contains(response.Body.String(), "kept changing") {
		t.Fatalf("stale instance reported as a changing table: %s", response.Body.String())
	}
}

// A service account needs the read scope as well as scripts:write: saving
// copies rows it could otherwise not read into a pool.
func TestProjectLiveTableSaveAsPoolRequiresReadScope(t *testing.T) {
	server, store, d := newProjectOperatorServer(t)
	enableTrustedHeaderAuth(t, server)
	now := time.Now().UTC()
	for _, account := range []struct {
		key    string
		scopes []string
		want   int
	}{
		{"save-write-only", []string{"scripts:write"}, http.StatusForbidden},
		{"save-read-only", []string{"read"}, http.StatusForbidden},
		{"save-both", []string{"scripts:write", "read"}, http.StatusCreated},
	} {
		if err := store.SaveServiceAccount(&storage.ServiceAccount{ID: account.key, Name: account.key, KeyHash: hashAPIKey(account.key), Active: true, GlobalRoles: []string{RoleEditor}, Scopes: account.scopes, CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
		body := `{"idempotency_key":"` + uuid.NewString() + `","expected_instance_id":"` + d.CurrentInstanceID + `","output_pool_name":"` + account.key + `"}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/projects/"+d.ProjectID+"/live-tables/"+d.ID+"/save-as-pool", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-APEXLoad-API-Key", account.key)
		response := httptest.NewRecorder()
		server.mux.ServeHTTP(response, req)
		if response.Code != account.want {
			t.Fatalf("%s = %d %s, want %d", account.key, response.Code, response.Body.String(), account.want)
		}
	}
	pools, err := store.ListDataPoolsForProject(false, d.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	if len(pools) != 1 || pools[0].Name != "save-both" {
		t.Fatalf("pools = %+v, want only the one saved with both scopes", pools)
	}
}

// Leased work is copied as available rows; quarantined work stays out of runs.
func TestProjectTableSnapshotRowsMapStates(t *testing.T) {
	rows := projectTableSnapshotRows([]livetable.Row{
		{ID: "a", Values: map[string]string{"v": "1"}, State: "available"},
		{ID: "l", Values: map[string]string{"v": "2"}, State: "leased"},
		{ID: "q", Values: map[string]string{"v": "3"}, State: "quarantined"},
		{Values: map[string]string{"v": ""}},
	})
	want := []string{"available", "available", "disabled", "available"}
	for index, row := range rows {
		if row.Status != want[index] {
			t.Fatalf("row %d status = %q, want %q", index, row.Status, want[index])
		}
	}
	if rows[3].ID != "" || rows[3].Data["v"] != "" {
		t.Fatalf("positional row = %+v", rows[3])
	}
}
