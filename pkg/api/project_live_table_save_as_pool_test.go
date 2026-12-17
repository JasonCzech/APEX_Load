package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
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

// Work a run may still be processing (leased) and quarantined work are saved
// disabled, so runs reading the pool skip them; positional rows keep no id.
func TestPoolRowsFromLiveTableMapStates(t *testing.T) {
	rows, leased := poolRowsFromLiveTable([]livetable.Row{
		{ID: "a", Values: map[string]string{"v": "1"}, State: "available"},
		{ID: "l", Values: map[string]string{"v": "2"}, State: "leased"},
		{ID: "q", Values: map[string]string{"v": "3"}, State: "quarantined"},
		{Values: map[string]string{"v": ""}},
	})
	want := []string{"available", "disabled", "disabled", "available"}
	for index, row := range rows {
		if row.Status != want[index] {
			t.Fatalf("row %d status = %q, want %q", index, row.Status, want[index])
		}
	}
	if leased != 1 {
		t.Fatalf("leased = %d, want 1", leased)
	}
	if rows[3].ID != "" || rows[3].Data["v"] != "" {
		t.Fatalf("positional row = %+v", rows[3])
	}
}

func saveBody(instance, name string) string {
	return `{"idempotency_key":"` + uuid.NewString() + `","expected_instance_id":"` + instance + `","output_pool_name":"` + name + `"}`
}

func decodeSaved(t *testing.T, response *httptest.ResponseRecorder) ProjectLiveTableSaveAsPoolResponse {
	t.Helper()
	var saved ProjectLiveTableSaveAsPoolResponse
	if err := json.Unmarshal(response.Body.Bytes(), &saved); err != nil {
		t.Fatalf("decode %s: %v", response.Body.String(), err)
	}
	return saved
}

func appendProjectTableRows(t *testing.T, server *Server, d *storage.ProjectLiveTableDefinition, values ...string) {
	t.Helper()
	for index, value := range values {
		input := projectOperatorInput(d.CurrentInstanceID)
		input.ExpectedRevision = fmt.Sprint(index)
		input.Values = map[string]string{"value": value}
		if _, err := server.runner.projectLiveTableService().ExecuteOperator(context.Background(), d.ProjectID, d.ID, "seed-operator", input, projectOperatorAudit(d, "seed-operator")); err != nil {
			t.Fatal(err)
		}
	}
}

// An archived table, and a reset table's former instance, can be saved while retained.
func TestProjectLiveTableSaveAsPoolReadsRetainedInstances(t *testing.T) {
	for _, action := range []string{"archive", "reset"} {
		t.Run(action, func(t *testing.T) {
			server, _, d := newProjectOperatorServer(t)
			appendProjectTableRows(t, server, d, "kept")
			ctx := context.Background()
			svc := server.runner.projectLiveTableService()
			quiesced, err := svc.ChangeLifecycle(ctx, ProjectLiveTableLifecycleInput{ProjectID: d.ProjectID, TableID: d.ID, Action: "quiesce", Reason: "test", ExpectedDefinitionRevision: d.Revision, ExpectedInstanceID: d.CurrentInstanceID, ExpectedRevision: 1})
			if err != nil {
				t.Fatal(err)
			}
			command := ProjectLiveTableLifecycleInput{ProjectID: d.ProjectID, TableID: d.ID, Action: action, Reason: "test", ExpectedDefinitionRevision: quiesced.Revision, ExpectedInstanceID: d.CurrentInstanceID, ExpectedRevision: 1}
			if action == "reset" {
				_, err = svc.Reset(ctx, ProjectLiveTableResetInput{ProjectLiveTableLifecycleInput: command})
			} else {
				_, err = svc.ChangeLifecycle(ctx, command)
			}
			if err != nil {
				t.Fatal(err)
			}
			enableTrustedHeaderAuth(t, server)
			response := saveProjectTableAsPool(t, server, d, d.ProjectID+"="+RoleEditor, saveBody(d.CurrentInstanceID, "from "+action))
			if response.Code != http.StatusCreated {
				t.Fatalf("save %s = %d %s, want 201", action, response.Code, response.Body.String())
			}
			if saved := decodeSaved(t, response); saved.RowCount != 1 {
				t.Fatalf("saved %+v, want the retained row", saved)
			}
		})
	}
}

// Shared-column rows have no record ids; the pool gives them its own.
func TestProjectLiveTableSaveAsPoolSavesSharedColumns(t *testing.T) {
	server, store, _ := newProjectOperatorServer(t)
	svc := server.runner.projectLiveTableService()
	d, err := svc.Create(context.Background(), ProjectLiveTableCreateInput{ProjectID: storage.DefaultProjectID, Name: "Columns", ActorSubject: "dev-mode", Config: storage.ProjectLiveTableConfig{Profile: "vts_columns", Columns: []string{"value"}}})
	if err != nil {
		t.Fatal(err)
	}
	appendProjectTableRows(t, server, d, "one", "two")
	enableTrustedHeaderAuth(t, server)
	response := saveProjectTableAsPool(t, server, d, d.ProjectID+"="+RoleEditor, saveBody(d.CurrentInstanceID, "columns copy"))
	if response.Code != http.StatusCreated {
		t.Fatalf("save = %d %s", response.Code, response.Body.String())
	}
	rows, err := store.ListDataPoolRows(decodeSaved(t, response).DataPool.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].ID == "" || rows[0].ID == rows[1].ID {
		t.Fatalf("rows = %+v, want two with their own ids", rows)
	}
}

// A table that keeps changing is read again, then refused; one that settles is saved.
func TestProjectLiveTableSaveAsPoolRereadsAChangingTable(t *testing.T) {
	server, _, d := newProjectOperatorServer(t)
	appendProjectTableRows(t, server, d, "row")
	enableTrustedHeaderAuth(t, server)
	real := readProjectTableSnapshot
	t.Cleanup(func() { readProjectTableSnapshot = real })
	for _, tc := range []struct {
		changes  int
		want     int
		contains string
	}{
		{2, http.StatusCreated, `"row_count":1`},
		{projectTableSnapshotAttempts, http.StatusConflict, "kept changing"},
	} {
		calls := 0
		readProjectTableSnapshot = func(ctx context.Context, core *livetable.Table) ([]livetable.Row, []string, uint64, error) {
			calls++
			if calls <= tc.changes {
				return nil, nil, 0, errLiveTableExportChanged
			}
			return real(ctx, core)
		}
		response := saveProjectTableAsPool(t, server, d, d.ProjectID+"="+RoleEditor, saveBody(d.CurrentInstanceID, fmt.Sprint("changes ", tc.changes)))
		if response.Code != tc.want || !strings.Contains(response.Body.String(), tc.contains) {
			t.Fatalf("%d changes = %d %s, want %d containing %q", tc.changes, response.Code, response.Body.String(), tc.want, tc.contains)
		}
		if want := min(tc.changes+1, projectTableSnapshotAttempts); calls != want {
			t.Fatalf("%d changes read %d times, want %d", tc.changes, calls, want)
		}
	}
	// The real reader against a table over the export bound (lowered to reach it).
	readProjectTableSnapshot = real
	maxRows := liveTableExportMaxRows
	liveTableExportMaxRows = 0
	response := saveProjectTableAsPool(t, server, d, d.ProjectID+"="+RoleEditor, saveBody(d.CurrentInstanceID, "too large"))
	liveTableExportMaxRows = maxRows
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "8 MiB") {
		t.Fatalf("too large = %d %s", response.Code, response.Body.String())
	}
	// Leased rows are saved disabled and counted in the answer.
	readProjectTableSnapshot = func(context.Context, *livetable.Table) ([]livetable.Row, []string, uint64, error) {
		return []livetable.Row{{ID: "busy", Values: map[string]string{"value": "x"}, State: "leased"}}, []string{"value"}, 7, nil
	}
	response = saveProjectTableAsPool(t, server, d, d.ProjectID+"="+RoleEditor, saveBody(d.CurrentInstanceID, "leased"))
	if saved := decodeSaved(t, response); response.Code != http.StatusCreated || saved.LeasedRows != 1 || saved.Revision != "7" {
		t.Fatalf("leased save = %d %+v", response.Code, saved)
	}
}

// The owner can change while the table is read; nothing is written then.
func TestProjectLiveTableSaveAsPoolRefusesAfterAnOwnerChange(t *testing.T) {
	server, store, d := newProjectOperatorServer(t)
	appendProjectTableRows(t, server, d, "row")
	enableTrustedHeaderAuth(t, server)
	real := readProjectTableSnapshot
	t.Cleanup(func() { readProjectTableSnapshot = real })
	readProjectTableSnapshot = func(ctx context.Context, core *livetable.Table) ([]livetable.Row, []string, uint64, error) {
		rows, columns, revision, err := real(ctx, core)
		server.runner.stopProjectLiveTableLeadership()
		return rows, columns, revision, err
	}
	response := saveProjectTableAsPool(t, server, d, d.ProjectID+"="+RoleEditor, saveBody(d.CurrentInstanceID, "late"))
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "owner changed") {
		t.Fatalf("owner change = %d %s, want 409", response.Code, response.Body.String())
	}
	if pools, _ := store.ListDataPoolsForProject(true, d.ProjectID); len(pools) != 0 {
		t.Fatalf("pools after owner change = %d, want 0", len(pools))
	}
}

// auditFailingStore refuses the save's required audit records on demand.
type auditFailingStore struct {
	SQLiteStore *storage.SQLiteStore
	failStatus  atomic.Value
}

func (s *auditFailingStore) SaveAuditEvent(event *storage.AuditEvent) error {
	if status, _ := s.failStatus.Load().(string); status != "" && event.Action == "project_live_table.save_as_pool" && event.Status == status {
		return errors.New("audit storage is down")
	}
	return s.SQLiteStore.SaveAuditEvent(event)
}

// The save is audited or not done: a begin that cannot be recorded saves
// nothing, and a success that cannot be recorded is recorded by the retry,
// which answers from the pool the first attempt made.
func TestProjectLiveTableSaveAsPoolRequiresItsAudit(t *testing.T) {
	base, err := storage.NewSQLiteStore(t.TempDir() + "/audit.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = base.Close() })
	fake := &auditFailingStore{SQLiteStore: base}
	server := NewServer(ServerConfig{Store: sqliteOverlay(fake), MaxConcurrent: 4, BrunoArtifactWrapper: testContinuityWrapper(t)})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = server.shutdown(ctx)
	})
	d, err := server.runner.projectLiveTableService().Create(context.Background(), ProjectLiveTableCreateInput{ProjectID: storage.DefaultProjectID, Name: "Audited", ActorSubject: "dev-mode", Config: storage.ProjectLiveTableConfig{Columns: []string{"value"}}})
	if err != nil {
		t.Fatal(err)
	}
	appendProjectTableRows(t, server, d, "row")
	enableTrustedHeaderAuth(t, server)

	fake.failStatus.Store("pending")
	if response := saveProjectTableAsPool(t, server, d, d.ProjectID+"="+RoleEditor, saveBody(d.CurrentInstanceID, "unaudited")); response.Code != http.StatusServiceUnavailable {
		t.Fatalf("begin audit down = %d %s, want 503", response.Code, response.Body.String())
	}
	if pools, _ := base.ListDataPoolsForProject(true, d.ProjectID); len(pools) != 0 {
		t.Fatalf("pools with the audit down = %d, want 0", len(pools))
	}

	fake.failStatus.Store("success")
	body := saveBody(d.CurrentInstanceID, "audited later")
	// A 5xx carries only a reference; the client keeps the request as uncertain and retries it.
	if response := saveProjectTableAsPool(t, server, d, d.ProjectID+"="+RoleEditor, body); response.Code != http.StatusServiceUnavailable {
		t.Fatalf("success audit down = %d %s, want 503", response.Code, response.Body.String())
	}
	fake.failStatus.Store("")
	response := saveProjectTableAsPool(t, server, d, d.ProjectID+"="+RoleEditor, body)
	if saved := decodeSaved(t, response); response.Code != http.StatusOK || !saved.Replayed || saved.RowCount != 1 {
		t.Fatalf("retry = %d %+v, want the replayed pool", response.Code, saved)
	}
	events, err := base.ListAuditEvents(storage.AuditEventFilter{Action: "project_live_table.save_as_pool", Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	replayed := false
	for _, event := range events {
		if event.Status == "success" && fmt.Sprint(event.Details["replayed"]) == "true" {
			replayed = true
		}
	}
	if !replayed {
		t.Fatalf("no successful replay audit among %d events", len(events))
	}
}

func TestProjectLiveTableSaveAsPoolWithFilterQuery(t *testing.T) {
	server, store, d := newProjectOperatorServer(t)
	svc := server.runner.projectLiveTableService()
	enableTrustedHeaderAuth(t, server)
	for i, val := range []string{"east-2", "west-1", "east-1"} {
		input := projectOperatorInput(d.CurrentInstanceID)
		input.ExpectedRevision = fmt.Sprint(i)
		input.Values = map[string]string{"value": val}
		if _, err := svc.ExecuteOperator(context.Background(), d.ProjectID, d.ID, "seed-op", input, projectOperatorAudit(d, "seed-op")); err != nil {
			t.Fatal(err)
		}
	}
	key := uuid.NewString()
	reqBody := `{"idempotency_key":"` + key + `","expected_instance_id":"` + d.CurrentInstanceID + `","output_pool_name":"East subset","filter_query":{"search":"east","sort":"value","order":"asc"}}`
	resp := saveProjectTableAsPool(t, server, d, d.ProjectID+"="+RoleEditor, reqBody)
	if resp.Code != http.StatusCreated {
		t.Fatalf("filtered save status = %d %s, want 201", resp.Code, resp.Body.String())
	}
	saved := decodeSaved(t, resp)
	if saved.RowCount != 2 || saved.DataPool == nil {
		t.Fatalf("filtered saved = %+v, want RowCount=2", saved)
	}
	rows, err := store.ListDataPoolRows(saved.DataPool.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].Data["value"] != "east-1" || rows[1].Data["value"] != "east-2" {
		t.Fatalf("saved rows = %+v, want [east-1, east-2]", rows)
	}

	// Same key + same filter replays cleanly.
	replay := saveProjectTableAsPool(t, server, d, d.ProjectID+"="+RoleEditor, reqBody)
	if replay.Code != http.StatusOK || !decodeSaved(t, replay).Replayed {
		t.Fatalf("filtered replay = %d %s, want 200 replayed", replay.Code, replay.Body.String())
	}

	// Same key + different filter is refused with 409.
	otherFilter := strings.Replace(reqBody, `"search":"east"`, `"search":"west"`, 1)
	if mismatch := saveProjectTableAsPool(t, server, d, d.ProjectID+"="+RoleEditor, otherFilter); mismatch.Code != http.StatusConflict {
		t.Fatalf("mismatched filter replay = %d %s, want 409", mismatch.Code, mismatch.Body.String())
	}
}
