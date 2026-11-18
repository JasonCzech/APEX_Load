package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/storage"
)

func linkTestScriptBody(projectID, poolID string) map[string]any {
	return map[string]any{"project_id": projectID, "script": map[string]any{
		"name": "Linked", "version": "1", "protocol": "http",
		"config":       map[string]any{"base_url": "https://example.test"},
		"actions":      []map[string]any{{"name": "request", "type": "request", "method": "GET", "target": "/"}},
		"data_sources": []map[string]any{{"name": "users", "type": "data_pool", "pool_id": poolID, "pool_name": "Accounts", "strategy": "sequential", "first_row_header": false}},
	}}
}

func serveLinkTestJSON(t *testing.T, s *Server, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var reader *bytes.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(encoded)
	} else {
		reader = bytes.NewReader(nil)
	}
	request := httptest.NewRequest(method, path, reader)
	request.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.mux.ServeHTTP(w, request)
	return w
}

// A script may link only a data pool of its own project. The answer is the
// same for a missing pool and another project's pool, and nothing is stored.
func TestScriptSaveRefusesALinkOutsideItsProject(t *testing.T) {
	s, store := newAuditTestServer(t)
	defer store.Close()
	now := time.Now().UTC()
	for _, project := range []string{"link-a", "link-b"} {
		if err := store.SaveProject(&storage.Project{ID: project, Name: project, CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	for _, pool := range []*storage.SharedDataPool{{ID: "link-pool-a", ProjectID: "link-a", Name: "Accounts"}, {ID: "link-pool-b", ProjectID: "link-b", Name: "Accounts"}} {
		if err := store.SaveDataPool(pool); err != nil {
			t.Fatal(err)
		}
	}
	for _, poolID := range []string{"link-pool-b", "link-pool-missing"} {
		w := serveLinkTestJSON(t, s, http.MethodPost, "/api/v1/scripts", linkTestScriptBody("link-a", poolID))
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "is not a data pool in this project") {
			t.Fatalf("link to %s: %d %s", poolID, w.Code, w.Body)
		}
	}
	w := serveLinkTestJSON(t, s, http.MethodPost, "/api/v1/scripts", linkTestScriptBody("link-a", "link-pool-a"))
	if w.Code != http.StatusCreated && w.Code != http.StatusOK {
		t.Fatalf("link to the project's own pool: %d %s", w.Code, w.Body)
	}

	// The linked pool cannot be deleted; the refusal names the script.
	w = serveLinkTestJSON(t, s, http.MethodDelete, "/api/v1/data-pools/link-pool-a", nil)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `linked by the script \"Linked\"`) || !strings.Contains(w.Body.String(), `"code":"data_pool_in_use"`) {
		t.Fatalf("delete linked pool: %d %s", w.Code, w.Body)
	}
}

// The preview route has no project, so it never reads data pool rows.
func TestParameterPreviewDoesNotReadDataPoolRows(t *testing.T) {
	s, store := newAuditTestServer(t)
	defer store.Close()
	body := map[string]any{
		"name":         "email",
		"vuser":        1,
		"iteration":    1,
		"occurrence":   1,
		"parameters":   []map[string]any{{"name": "email", "type": "file", "data_source": "users", "column": "email"}},
		"data_sources": []map[string]any{{"name": "users", "type": "data_pool", "pool_id": "any-pool"}},
	}
	w := httptest.NewRecorder()
	encoded, _ := json.Marshal(body)
	s.handlePreviewParameter(w, httptest.NewRequest(http.MethodPost, "/api/v1/dsl/parameter-preview", bytes.NewReader(encoded)))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Data pool rows are not loaded in this preview") {
		t.Fatalf("preview: %d %s", w.Code, w.Body)
	}
}

// A link's choice of data pool (id, and the name and columns copied from it)
// is local to its project: copies that link their own projects' pools hash
// alike. The dataset itself is content.
func TestLibraryScriptHashIgnoresDataPoolIDs(t *testing.T) {
	script := func(poolID string) *dsl.Script {
		return &dsl.Script{Name: "Linked", Version: "1", Protocol: "http", DataSources: []dsl.DataSource{{Name: "users", Type: dsl.DataSourceTypeDataPool, PoolID: poolID, PoolName: "Accounts"}}}
	}
	first, second := script("pool-in-a"), script("pool-in-b")
	if hashLibraryScript(first) != hashLibraryScript(second) {
		t.Fatal("library hash depends on the project-local data pool id")
	}
	if first.DataSources[0].PoolID != "pool-in-a" {
		t.Fatal("hashing changed the script's own link")
	}
	chosenHere := script("pool-in-b")
	chosenHere.DataSources[0].PoolName = "Customers"
	chosenHere.DataSources[0].Columns = []string{"email"}
	if hashLibraryScript(first) != hashLibraryScript(chosenHere) {
		t.Fatal("library hash depends on the linked data pool's name or columns")
	}
	renamed := script("pool-in-a")
	renamed.DataSources[0].Name = "buyers"
	if hashLibraryScript(first) == hashLibraryScript(renamed) {
		t.Fatal("library hash ignores the dataset name")
	}
}

// A library import cannot carry another project's data pool into this one:
// a link this project cannot resolve arrives waiting to be chosen again,
// keeping the pool's name, and one it can resolve keeps its id.
func TestLibraryImportKeepsUnresolvedDataPoolLinksByName(t *testing.T) {
	s, store := newAuditTestServer(t)
	defer store.Close()
	now := time.Now().UTC()
	if err := store.SaveProject(&storage.Project{ID: "project-b", Name: "B", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveDataPool(&storage.SharedDataPool{ID: "pool-local", ProjectID: "project-b", Name: "Local"}); err != nil {
		t.Fatal(err)
	}
	item := func(id, poolID string) LibraryBundleItem {
		definition := libraryTestScript(id, "Linked "+id, "project-a", "/"+id)
		definition.DataSources = []dsl.DataSource{{Name: "users", Type: dsl.DataSourceTypeDataPool, PoolID: poolID, PoolName: "Accounts"}}
		return LibraryBundleItem{Kind: "script", SourceInstanceID: "source-1", SourceItemID: id, ProjectID: "project-a", Name: definition.Name,
			ContentHash: hashLibraryScript(definition), ContentHashVersion: libraryScriptHashVersionUnmasked, Script: definition}
	}
	w := httptest.NewRecorder()
	s.mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/library/import", bytes.NewReader(marshalLibraryTestJSON(t, LibraryImportRequest{
		Bundle:    LibraryBundle{SchemaVersion: libraryBundleSchemaVersion, Items: []LibraryBundleItem{item("foreign", "pool-elsewhere"), item("local", "pool-local")}},
		ProjectID: "project-b",
	}))))
	if w.Code != http.StatusCreated {
		t.Fatalf("import: %d %s", w.Code, w.Body)
	}
	links := map[string]dsl.DataSource{}
	for _, stored := range s.runner.ListScriptsFiltered("project-b", nil) {
		links[stored.Script.Name] = stored.Script.DataSources[0]
	}
	if got := links["Linked foreign"]; got.PoolID != "" || got.PoolName != "Accounts" || !got.IsDataPoolLink() {
		t.Fatalf("foreign link = %#v", got)
	}
	if got := links["Linked local"]; got.PoolID != "pool-local" {
		t.Fatalf("local link = %#v", got)
	}
}

// A link this project cannot resolve takes the one active data pool here with
// its name (ignoring case); with none or several, it waits to be chosen again
// and the import says so.
func TestLibraryImportRelinksADataPoolByName(t *testing.T) {
	s, store := newAuditTestServer(t)
	defer store.Close()
	now := time.Now().UTC()
	for _, project := range []string{"project-b", "project-c"} {
		if err := store.SaveProject(&storage.Project{ID: project, Name: project, CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	archived := now
	for _, pool := range []*storage.SharedDataPool{
		{ID: "pool-accounts", ProjectID: "project-b", Name: "accounts"},
		{ID: "pool-accounts-old", ProjectID: "project-b", Name: "Accounts", ArchivedAt: &archived},
		{ID: "pool-twin-1", ProjectID: "project-b", Name: "Twins"},
		{ID: "pool-twin-2", ProjectID: "project-b", Name: "twins"},
		{ID: "pool-other-project", ProjectID: "project-c", Name: "Orders"},
	} {
		if err := store.SaveDataPool(pool); err != nil {
			t.Fatal(err)
		}
	}
	item := func(id, poolName string) LibraryBundleItem {
		definition := libraryTestScript(id, "Linked "+id, "project-a", "/"+id)
		definition.DataSources = []dsl.DataSource{{Name: "users", Type: dsl.DataSourceTypeDataPool, PoolID: "pool-elsewhere", PoolName: poolName}}
		return LibraryBundleItem{Kind: "script", SourceInstanceID: "source-1", SourceItemID: id, ProjectID: "project-a", Name: definition.Name,
			ContentHash: hashLibraryScript(definition), ContentHashVersion: libraryScriptHashVersionUnmasked, Script: definition}
	}
	w := httptest.NewRecorder()
	s.mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/library/import", bytes.NewReader(marshalLibraryTestJSON(t, LibraryImportRequest{
		Bundle:    LibraryBundle{SchemaVersion: libraryBundleSchemaVersion, Items: []LibraryBundleItem{item("one", " Accounts "), item("two", "Twins"), item("none", "Orders")}},
		ProjectID: "project-b",
	}))))
	if w.Code != http.StatusCreated {
		t.Fatalf("import: %d %s", w.Code, w.Body)
	}
	var response LibraryImportResponse
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	links := map[string]dsl.DataSource{}
	for _, stored := range s.runner.ListScriptsFiltered("project-b", nil) {
		links[stored.Script.Name] = stored.Script.DataSources[0]
	}
	if got := links["Linked one"]; got.PoolID != "pool-accounts" || got.PoolName != "accounts" {
		t.Fatalf("one match = %#v", got)
	}
	if got := links["Linked two"]; got.PoolID != "" || got.PoolName != "Twins" {
		t.Fatalf("two matches = %#v", got)
	}
	if got := links["Linked none"]; got.PoolID != "" || got.PoolName != "Orders" {
		t.Fatalf("no match = %#v", got)
	}
	joined := strings.Join(response.Warnings, "\n")
	for _, want := range []string{
		`script "Linked two": dataset "users" links the data pool "Twins", and 2 data pools of this project have that name`,
		`script "Linked none": dataset "users" links the data pool "Orders", which this project does not have`,
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("warnings %q lack %q", response.Warnings, want)
		}
	}
	if strings.Contains(joined, "Linked one") {
		t.Fatalf("a relinked script warned: %q", response.Warnings)
	}
}

// A re-import must not undo the link the author chose in this project: the
// arriving link (another project's id, or one waiting to be chosen again)
// does not resolve here, and the library hash ignores pool ids, so the
// update is not a local change.
func TestLibraryReimportKeepsTheLinkChosenInThisProject(t *testing.T) {
	for _, arriving := range []string{"pool-elsewhere", ""} {
		t.Run("arriving id "+arriving, func(t *testing.T) {
			s, store := newAuditTestServer(t)
			defer store.Close()
			now := time.Now().UTC()
			if err := store.SaveProject(&storage.Project{ID: "project-b", Name: "B", CreatedAt: now}); err != nil {
				t.Fatal(err)
			}
			// Named apart from the arriving link, so the first import cannot relink by name.
			if err := store.SaveDataPool(&storage.SharedDataPool{ID: "pool-local", ProjectID: "project-b", Name: "Local customers"}); err != nil {
				t.Fatal(err)
			}
			item := func(target string) LibraryBundleItem {
				definition := libraryTestScript("src1", "Linked", "project-a", target)
				definition.DataSources = []dsl.DataSource{{Name: "users", Type: dsl.DataSourceTypeDataPool, PoolID: arriving, PoolName: "Accounts"}}
				return LibraryBundleItem{Kind: "script", SourceInstanceID: "source-1", SourceItemID: "src1", ProjectID: "project-a", Name: definition.Name,
					ContentHash: hashLibraryScript(definition), ContentHashVersion: libraryScriptHashVersionUnmasked, Script: definition}
			}
			doImport := func(it LibraryBundleItem) {
				w := httptest.NewRecorder()
				s.mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/library/import", bytes.NewReader(marshalLibraryTestJSON(t, LibraryImportRequest{
					Bundle: LibraryBundle{SchemaVersion: libraryBundleSchemaVersion, Items: []LibraryBundleItem{it}}, ProjectID: "project-b",
				}))))
				if w.Code != http.StatusCreated && w.Code != http.StatusOK {
					t.Fatalf("import: %d %s", w.Code, w.Body)
				}
			}
			doImport(item("/v1"))
			list := s.runner.ListScriptsFiltered("project-b", nil)
			if len(list) != 1 || list[0].Script.DataSources[0].PoolID != "" {
				t.Fatalf("first import = %#v", list)
			}
			// The author links the local data pool, as the editor saves a link:
			// its id, name and columns.
			local := cloneScriptDefinition(list[0].Script)
			local.DataSources[0].PoolID = "pool-local"
			local.DataSources[0].PoolName = "Local customers"
			local.DataSources[0].Columns = []string{"email"}
			if _, _, err := s.runner.UpdateScriptDurable(local.ID, local); err != nil {
				t.Fatal(err)
			}
			doImport(item("/v2"))
			got, _ := s.runner.GetScript(local.ID)
			if got.Script.Actions[0].Target != "/v2" {
				t.Fatalf("the re-import did not update the script: target %q", got.Script.Actions[0].Target)
			}
			if link := got.Script.DataSources[0]; link.PoolID != "pool-local" || link.PoolName != "Local customers" || len(link.Columns) != 1 {
				t.Fatalf("re-import changed the destination's chosen link: %#v", link)
			}
		})
	}
}

// A scenario binding with a link's name replaces the link (the user decision
// of 2026-11-16: the script declares, the test supplies). A link nothing
// replaces is kept, so it reaches the engine's refusal.
func TestScenarioBindingReplacesADataPoolLink(t *testing.T) {
	sources := []dsl.DataSource{
		{Name: "Users", Type: dsl.DataSourceTypeDataPool, PoolID: "pool-script"},
		{Name: "orders", Type: dsl.DataSourceTypeDataPool, PoolID: "pool-orders"},
	}
	kept, replaced, err := replaceBoundScriptDataSources(sources, []storage.ScenarioDataPoolBinding{{Alias: "users", PoolID: "pool-scenario"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(replaced) != 1 || replaced[0] != "Users" || len(kept) != 1 || kept[0].Name != "orders" || !kept[0].IsDataPoolLink() || kept[0].PoolID != "pool-orders" {
		t.Fatalf("kept=%#v replaced=%v", kept, replaced)
	}
}

func TestAllocationPreviewNamesADataPoolLink(t *testing.T) {
	body, _ := json.Marshal(map[string]any{
		"vusers":       1,
		"parameters":   []map[string]any{{"name": "email", "type": "file", "data_source": "users", "column": "email", "selection": "unique"}},
		"data_sources": []map[string]any{{"name": "users", "type": "data_pool", "pool_id": "any-pool"}},
	})
	w := httptest.NewRecorder()
	(&Server{}).handlePreviewParameterAllocation(w, httptest.NewRequest(http.MethodPost, "/api/v1/dsl/parameter-allocation-preview", bytes.NewReader(body)))
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "cannot read data pool rows") {
		t.Fatalf("allocation preview: %d %s", w.Code, w.Body)
	}
}

// An import that links a data pool outside the destination project is a
// client problem: 409 with the dataset named, not a 500.
func TestImportBatchFailureAnswersALinkRefusalWithConflict(t *testing.T) {
	refusal := fmt.Errorf("commit: %w", fmt.Errorf("%w: data source %q links %q, which is not a data pool in this project", storage.ErrScriptDataPoolLink, "users", "pool-elsewhere"))
	w := httptest.NewRecorder()
	writeImportBatchFailure(w, &importBatchFailure{Stage: importBatchCommitStage, Err: refusal}, jmeterImportBatchMessages)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `which is not a data pool in this project`) || strings.Contains(w.Body.String(), "invalid data pool link") {
		t.Fatalf("batch failure: %d %s", w.Code, w.Body)
	}
}
