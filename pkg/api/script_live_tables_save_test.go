package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/storage"
)

// createScriptLinkTestProjectTable creates an active project live table in
// the default project.
func createScriptLinkTestProjectTable(t *testing.T, store *storage.SQLiteStore, id, name string) {
	t.Helper()
	held, lease, err := store.TryAcquireSchedulerLeaseTerm("live-execution", "owner-test", time.Now().UTC(), time.Minute)
	if err != nil || !held {
		t.Fatalf("TryAcquireSchedulerLeaseTerm: held=%v err=%v", held, err)
	}
	instance := id + "-instance"
	if _, err := store.CreateProjectLiveTable(context.Background(), storage.ProjectLiveTableCreate{
		Definition: storage.ProjectLiveTableDefinition{ID: id, ProjectID: storage.DefaultProjectID, Name: name, CurrentInstanceID: instance, RetentionDays: 7,
			Config: storage.ProjectLiveTableConfig{Profile: "native_queue", Columns: []string{"id"}, MaxReceipts: 100}},
		Instance:   storage.ProjectLiveTableInstance{ID: instance, TableID: id, ProjectID: storage.DefaultProjectID, SeedDigest: "seed"},
		Checkpoint: []byte(`{}`),
	}, storage.LiveTableExecutionTerm{LeaseName: lease.Name, OwnerID: lease.OwnerID, Generation: lease.Generation}); err != nil {
		t.Fatalf("CreateProjectLiveTable: %v", err)
	}
}

func liveLinkTestScriptBody(projectID string, source map[string]any) map[string]any {
	return map[string]any{"project_id": projectID, "script": map[string]any{
		"name": "Live linked", "version": "1", "protocol": "http",
		"config":       map[string]any{"base_url": "https://example.test"},
		"actions":      []map[string]any{{"name": "request", "type": "request", "method": "GET", "target": "/"}},
		"data_sources": []map[string]any{source},
	}}
}

// A script may link only a project live table of its own project, and a
// declaration the controller could not turn into a run binding is refused at
// save with the binding rule's message.
func TestScriptSaveChecksLiveTableLinks(t *testing.T) {
	s, store := newAuditTestServer(t)
	defer store.Close()
	createScriptLinkTestProjectTable(t, store, "project-table-orders", "Orders")
	project := storage.DefaultProjectID
	projectLink := func(tableID string) map[string]any {
		return map[string]any{"name": "orders", "type": "live_table", "strategy": "", "first_row_header": false,
			"live_table": map[string]any{"scope": "project", "project_table_id": tableID, "selection": "next"}}
	}
	for _, tableID := range []string{"project-table-missing"} {
		w := serveLinkTestJSON(t, s, http.MethodPost, "/api/v1/scripts", liveLinkTestScriptBody(project, projectLink(tableID)))
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "is not a project live table in this project") {
			t.Fatalf("link to %s: %d %s", tableID, w.Code, w.Body)
		}
	}
	w := serveLinkTestJSON(t, s, http.MethodPost, "/api/v1/scripts", liveLinkTestScriptBody(project, projectLink("project-table-orders")))
	if w.Code != http.StatusCreated && w.Code != http.StatusOK {
		t.Fatalf("link to the project's own table: %d %s", w.Code, w.Body)
	}
	unchosen := map[string]any{"name": "orders", "type": "live_table", "strategy": "", "first_row_header": false,
		"live_table": map[string]any{"scope": "project", "project_table_name": "Orders"}}
	if w := serveLinkTestJSON(t, s, http.MethodPost, "/api/v1/scripts", liveLinkTestScriptBody(project, unchosen)); w.Code != http.StatusCreated && w.Code != http.StatusOK {
		t.Fatalf("an unchosen link must save: %d %s", w.Code, w.Body)
	}
	invalid := map[string]any{"name": "work", "type": "live_table", "strategy": "", "first_row_header": false, "columns": []string{"id"},
		"live_table": map[string]any{"seed_policy": "empty", "end_mode": "write_back"}}
	w = serveLinkTestJSON(t, s, http.MethodPost, "/api/v1/scripts", liveLinkTestScriptBody(project, invalid))
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "write_back requires a native queue seeded from a data pool") {
		t.Fatalf("invalid declaration: %d %s", w.Code, w.Body)
	}
}

func TestClearUnresolvedLiveTableLinks(t *testing.T) {
	store, err := storage.NewSQLiteStore(t.TempDir() + "/apexload.db")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	createScriptLinkTestProjectTable(t, store, "project-table-orders", "Orders")
	createScriptLinkTestProjectTable(t, store, "project-table-jobs-1", "Jobs")
	createScriptLinkTestProjectTable(t, store, "project-table-jobs-2", "Jobs")
	link := func(name, tableID, tableName string) dsl.DataSource {
		return dsl.DataSource{Name: name, Type: dsl.DataSourceTypeLiveTable, LiveTable: &dsl.LiveTableLink{Scope: "project", ProjectTableID: tableID, ProjectTableName: tableName}}
	}
	script := &dsl.Script{ProjectID: storage.DefaultProjectID, DataSources: []dsl.DataSource{
		link("kept", "project-table-orders", "Orders"),
		link("by_name", "foreign-table", "Orders"),
		link("ambiguous", "foreign-table", "Jobs"),
		link("prior_wins", "foreign-table", "Orders"),
		link("unnamed", "", ""),
	}}
	prior := &dsl.Script{DataSources: []dsl.DataSource{link("prior_wins", "project-table-jobs-2", "Jobs")}}
	warnings := clearUnresolvedLiveTableLinks(store, script, prior)
	got := map[string]string{}
	for _, source := range script.DataSources {
		got[source.Name] = source.LiveTable.ProjectTableID + "|" + source.LiveTable.ProjectTableName
	}
	want := map[string]string{
		"kept":       "project-table-orders|Orders",
		"by_name":    "project-table-orders|Orders",
		"ambiguous":  "|Jobs",
		"prior_wins": "project-table-jobs-2|Jobs",
		"unnamed":    "|unnamed",
	}
	for name, value := range want {
		if got[name] != value {
			t.Errorf("%s = %q, want %q", name, got[name], value)
		}
	}
	joined := strings.Join(warnings, "\n")
	if len(warnings) != 2 || !strings.Contains(joined, `Live table "ambiguous": choose its project live table again (2 project live tables of this project are named "Jobs").`) || !strings.Contains(joined, `Live table "unnamed": choose its project live table again (it names no project live table).`) {
		t.Fatalf("warnings = %q", warnings)
	}
	if issues := dsl.ValidateScriptIssues(&dsl.Script{Name: "x", Version: "1", Protocol: "http", Config: dsl.ScriptConfig{BaseURL: "https://example.test"}, Actions: []dsl.Action{{Name: "r", Type: "request", Method: "GET", Target: "/"}}, DataSources: script.DataSources}); len(issues) != 0 {
		t.Fatalf("relinked declarations must stay valid: %q", issues)
	}
}

// An arriving script may not switch on saving a run's changes to a data pool;
// one that matches what the project already chose keeps it.
func TestArrivalTurnsOffNewWriteBack(t *testing.T) {
	seeded := func(endMode, output string) dsl.DataSource {
		return dsl.DataSource{Name: "work", Type: dsl.DataSourceTypeLiveTable, PoolID: "pool-1", LiveTable: &dsl.LiveTableLink{EndMode: endMode, OutputPoolName: output}}
	}
	t.Run("no prior", func(t *testing.T) {
		script := &dsl.Script{DataSources: []dsl.DataSource{seeded("write_back", "")}}
		warnings := clearUnresolvedLiveTableLinks(nil, script, nil)
		if script.DataSources[0].LiveTable.EndMode != "" || len(warnings) != 1 || !strings.Contains(warnings[0], "saving run changes to a data pool was turned off on import") {
			t.Fatalf("end mode %q, warnings %q", script.DataSources[0].LiveTable.EndMode, warnings)
		}
	})
	t.Run("prior differs", func(t *testing.T) {
		script := &dsl.Script{DataSources: []dsl.DataSource{seeded("save_as_new", "Arriving")}}
		prior := &dsl.Script{DataSources: []dsl.DataSource{seeded("save_as_new", "Chosen here")}}
		clearUnresolvedLiveTableLinks(nil, script, prior)
		if link := script.DataSources[0].LiveTable; link.EndMode != "" || link.OutputPoolName != "" {
			t.Fatalf("a differing output must be turned off, not switched: %#v", link)
		}
	})
	t.Run("prior writes back elsewhere", func(t *testing.T) {
		// Arriving save_as_new from another pool never becomes write_back.
		arriving := seeded("save_as_new", "Arriving")
		arriving.PoolID = "pool-2"
		script := &dsl.Script{DataSources: []dsl.DataSource{arriving}}
		prior := &dsl.Script{DataSources: []dsl.DataSource{seeded("write_back", "")}}
		warnings := clearUnresolvedLiveTableLinks(nil, script, prior)
		if link := script.DataSources[0].LiveTable; link.EndMode != "" || len(warnings) != 1 {
			t.Fatalf("link = %#v, warnings %q", link, warnings)
		}
	})
	t.Run("same mode, different seed pool", func(t *testing.T) {
		arriving := seeded("write_back", "")
		arriving.PoolID = "pool-2"
		script := &dsl.Script{DataSources: []dsl.DataSource{arriving}}
		prior := &dsl.Script{DataSources: []dsl.DataSource{seeded("write_back", "")}}
		clearUnresolvedLiveTableLinks(nil, script, prior)
		if link := script.DataSources[0].LiveTable; link.EndMode != "" {
			t.Fatalf("write-back retargeted to another pool must be turned off: %#v", link)
		}
	})
	t.Run("prior matches", func(t *testing.T) {
		script := &dsl.Script{DataSources: []dsl.DataSource{seeded("write_back", "")}}
		prior := &dsl.Script{DataSources: []dsl.DataSource{seeded("write_back", "")}}
		if warnings := clearUnresolvedLiveTableLinks(nil, script, prior); len(warnings) != 0 || script.DataSources[0].LiveTable.EndMode != "write_back" {
			t.Fatalf("warnings %q, link %#v", warnings, script.DataSources[0].LiveTable)
		}
	})
	t.Run("turning it off is kept", func(t *testing.T) {
		script := &dsl.Script{DataSources: []dsl.DataSource{seeded("discard", "")}}
		prior := &dsl.Script{DataSources: []dsl.DataSource{seeded("write_back", "")}}
		if warnings := clearUnresolvedLiveTableLinks(nil, script, prior); len(warnings) != 0 || script.DataSources[0].LiveTable.EndMode != "discard" {
			t.Fatalf("warnings %q, link %#v", warnings, script.DataSources[0].LiveTable)
		}
	})
}

func TestLibraryHashIgnoresLiveTableLocalChoices(t *testing.T) {
	script := func(poolID, tableID, endMode, selection string) *dsl.Script {
		return &dsl.Script{Name: "Live", Version: "1", Protocol: "http", DataSources: []dsl.DataSource{
			{Name: "work", Type: dsl.DataSourceTypeLiveTable, PoolID: poolID, PoolName: "Work " + poolID, Columns: []string{"id"}, LiveTable: &dsl.LiveTableLink{Selection: selection, EndMode: endMode}},
			{Name: "orders", Type: dsl.DataSourceTypeLiveTable, LiveTable: &dsl.LiveTableLink{Scope: "project", ProjectTableID: tableID, ProjectTableName: "Orders " + tableID, Selection: selection}},
		}}
	}
	first := script("pool-a", "table-a", "write_back", "next")
	if hashLibraryScript(first) != hashLibraryScript(script("pool-b", "table-b", "discard", "next")) {
		t.Fatal("library hash depends on project-local live table choices")
	}
	if first.DataSources[0].PoolID != "pool-a" || first.DataSources[0].LiveTable.EndMode != "write_back" || first.DataSources[1].LiveTable.ProjectTableID != "table-a" {
		t.Fatal("hashing changed the script's own declarations")
	}
	if hashLibraryScript(first) == hashLibraryScript(script("pool-a", "table-a", "write_back", "lease")) {
		t.Fatal("library hash ignores the authored selection")
	}
	withColumns := script("pool-a", "table-a", "write_back", "next")
	withColumns.DataSources[0].Columns = []string{"id", "state"}
	if hashLibraryScript(first) == hashLibraryScript(withColumns) {
		t.Fatal("library hash ignores a live table's authored columns")
	}
}

func TestLiveOutputSaveUsesDataPoolRequirement(t *testing.T) {
	s, store := newAuditTestServer(t)
	defer store.Close()
	saveAsNew := &dsl.Script{ProjectID: storage.DefaultProjectID, DataSources: []dsl.DataSource{{Name: "work", Type: dsl.DataSourceTypeLiveTable, PoolID: "pool-1", LiveTable: &dsl.LiveTableLink{EndMode: "save_as_new", OutputPoolName: "After"}}}}
	discard := &dsl.Script{ProjectID: storage.DefaultProjectID, DataSources: []dsl.DataSource{{Name: "work", Type: dsl.DataSourceTypeLiveTable, PoolID: "pool-1", LiveTable: &dsl.LiveTableLink{}}}}
	request := func(roles ...string) *http.Request {
		projectRoles := map[string]struct{}{}
		for _, role := range roles {
			projectRoles[role] = struct{}{}
		}
		user := &AuthenticatedUser{ID: "user-1", Subject: "user-1", ProjectRoles: map[string]map[string]struct{}{storage.DefaultProjectID: projectRoles}}
		r := httptest.NewRequest(http.MethodPost, "/api/v1/scripts", nil)
		return r.WithContext(context.WithValue(r.Context(), authUserContextKey{}, user))
	}
	w := httptest.NewRecorder()
	if s.requireDataPoolManageForLiveOutputs(w, request(RoleViewer), saveAsNew, nil) || w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), errLiveOutputNeedsDataPoolManage) {
		t.Fatalf("viewer saving a live output: %d %s", w.Code, w.Body)
	}
	if w := httptest.NewRecorder(); !s.requireDataPoolManageForLiveOutputs(w, request(RoleEditor), saveAsNew, nil) {
		t.Fatalf("editor saving a live output: %d %s", w.Code, w.Body)
	}
	if w := httptest.NewRecorder(); !s.requireDataPoolManageForLiveOutputs(w, request(RoleViewer), discard, nil) {
		t.Fatal("a declaration that saves nothing must not consult the data pool requirement")
	}
	if w := httptest.NewRecorder(); !s.requireDataPoolManageForLiveOutputs(w, request(RoleViewer), saveAsNew, saveAsNew) {
		t.Fatal("an unchanged live output must not be re-checked")
	}
}

func TestLiveTablePreviewsDoNotReadRows(t *testing.T) {
	s, store := newAuditTestServer(t)
	defer store.Close()
	body := map[string]any{
		"name": "id", "vuser": 1, "iteration": 1, "occurrence": 1,
		"parameters":   []map[string]any{{"name": "id", "type": "file", "data_source": "work", "column": "id"}},
		"data_sources": []map[string]any{{"name": "work", "type": "live_table", "pool_id": "any-pool", "live_table": map[string]any{}}},
	}
	w := serveLinkTestJSON(t, s, http.MethodPost, "/api/v1/dsl/parameter-preview", body)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Live table rows are not loaded in this preview") {
		t.Fatalf("preview: %d %s", w.Code, w.Body)
	}
}

// An id that cannot be checked is kept so the save reports it, unless the
// project already chose a table for the dataset.
func TestClearUnresolvedLiveTableLinksKeepsUncheckableIDs(t *testing.T) {
	link := dsl.DataSource{Name: "orders", Type: dsl.DataSourceTypeLiveTable, LiveTable: &dsl.LiveTableLink{Scope: "project", ProjectTableID: "arriving-table", ProjectTableName: "Orders"}}
	script := &dsl.Script{ProjectID: storage.DefaultProjectID, DataSources: []dsl.DataSource{link}}
	prior := &dsl.Script{DataSources: []dsl.DataSource{{Name: "orders", Type: "csv", InlineData: "id\n1\n", FirstRowHeader: true}}}
	clearUnresolvedLiveTableLinks(nil, script, prior)
	if got := script.DataSources[0].LiveTable.ProjectTableID; got != "arriving-table" {
		t.Fatalf("an id that cannot be checked was cleared: %q", got)
	}
}

// A declaration the DSL accepts but a run binding refuses is reported by
// validation and on arrival.
func TestLiveTableDeclarationIssuesAreReported(t *testing.T) {
	script := &dsl.Script{Name: "x", Version: "1", Protocol: "http", Config: dsl.ScriptConfig{BaseURL: "https://example.test"},
		Actions:     []dsl.Action{{Name: "r", Type: "request", Method: "GET", Target: "/"}},
		DataSources: []dsl.DataSource{{Name: "work", Type: dsl.DataSourceTypeLiveTable, PoolID: "p", LiveTable: &dsl.LiveTableLink{Durability: "durable", OperationTimeoutMS: 30000}}}}
	joined := strings.Join(buildScriptValidationResponse("", script).Issues, "\n")
	if !strings.Contains(joined, `data_sources[0] "work": durable live table operation timeout must be at least 65000 ms`) {
		t.Fatalf("validation = %q", joined)
	}
	warnings := clearUnresolvedLiveTableLinks(nil, script, nil)
	if len(warnings) != 1 || !strings.Contains(warnings[0], "Live table declaration cannot run as it is") {
		t.Fatalf("arrival warnings = %q", warnings)
	}
}

func TestLiveOutputWriteBackChecksTheSeedPool(t *testing.T) {
	s, store := newAuditTestServer(t)
	defer store.Close()
	if err := store.SaveDataPool(&storage.SharedDataPool{ID: "seed-pool", ProjectID: storage.DefaultProjectID, Name: "Seed"}); err != nil {
		t.Fatal(err)
	}
	writeBack := &dsl.Script{ProjectID: storage.DefaultProjectID, DataSources: []dsl.DataSource{{Name: "work", Type: dsl.DataSourceTypeLiveTable, PoolID: "seed-pool", LiveTable: &dsl.LiveTableLink{EndMode: "write_back"}}}}
	request := func(role string) *http.Request {
		user := &AuthenticatedUser{ID: "user-1", Subject: "user-1", ProjectRoles: map[string]map[string]struct{}{storage.DefaultProjectID: {role: {}}}}
		r := httptest.NewRequest(http.MethodPut, "/api/v1/scripts/s", nil)
		return r.WithContext(context.WithValue(r.Context(), authUserContextKey{}, user))
	}
	if w := httptest.NewRecorder(); !s.requireDataPoolManageForLiveOutputs(w, request(RoleEditor), writeBack, nil) {
		t.Fatalf("editor writing back to the project's pool: %d %s", w.Code, w.Body)
	}
	if w := httptest.NewRecorder(); s.requireDataPoolManageForLiveOutputs(w, request(RoleViewer), writeBack, nil) || w.Code != http.StatusForbidden {
		t.Fatalf("viewer writing back: %d %s", w.Code, w.Body)
	}
	moved := &dsl.Script{ProjectID: storage.DefaultProjectID, DataSources: []dsl.DataSource{{Name: "work", Type: dsl.DataSourceTypeLiveTable, PoolID: "other-pool", LiveTable: &dsl.LiveTableLink{EndMode: "write_back"}}}}
	if len(liveOutputsAdded(moved, writeBack)) != 1 {
		t.Fatal("a write-back moved to another seed pool must be checked again")
	}
}
