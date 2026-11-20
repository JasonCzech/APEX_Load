package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/storage"
)

// seedLinkedScriptServer stores a data pool with rows and a script whose
// dataset "customers" links it and whose request reads the given column.
func seedLinkedScriptServer(t *testing.T, column string) (*Server, storage.Store, string, string) {
	t.Helper()
	server, store := newRuntimeOverrideTestServer(t)
	now := time.Now().UTC()
	pool := &storage.SharedDataPool{ID: "pool-linked", Name: "Customers", ProjectID: storage.DefaultProjectID, Columns: []string{"customer_id", "tier"}, CreatedAt: now, UpdatedAt: now}
	if err := store.SaveDataPool(pool); err != nil {
		t.Fatal(err)
	}
	for i, id := range []string{"C-100", "C-200"} {
		if err := store.SaveDataPoolRow(&storage.SharedDataPoolRow{ID: "row-" + id, PoolID: pool.ID, Data: map[string]string{"customer_id": id}, CreatedAt: now.Add(time.Duration(i) * time.Millisecond), UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	script := httpScript("script-linked", "Linked")
	script.ProjectID = storage.DefaultProjectID
	script.Actions[0].Target = "/customers/{{data.customers." + column + "}}"
	script.DataSources = []dsl.DataSource{{Name: "customers", Type: dsl.DataSourceTypeDataPool, PoolID: pool.ID, PoolName: "Customers", Strategy: "random"}}
	if _, err := server.runner.StoreScriptDurable(script); err != nil {
		t.Fatalf("StoreScriptDurable: %v", err)
	}
	return server, store, script.ID, pool.ID
}

func linkedRunRequest(scriptID string, bindings ...storage.ScenarioDataPoolBinding) CreateTestRequest {
	return CreateTestRequest{Name: "Linked run", Duration: "1m", Groups: []CreateGroupEntry{{ScriptID: scriptID, VUsers: 1}}, DataPools: bindings}
}

// A test copies a linked data pool's active rows when it is created: the run
// reads inline CSV under the dataset's name and row strategy, the base script
// keeps the link, and the test records which data pool it copied.
func TestCreateTestCopiesALinkedDataPool(t *testing.T) {
	server, _, scriptID, poolID := seedLinkedScriptServer(t, "customer_id")
	created, err := server.runner.CreateTest(linkedRunRequest(scriptID))
	if err != nil {
		t.Fatalf("CreateTest: %v", err)
	}
	group := created.Groups[0]
	if len(group.LinkedDataPools) != 1 {
		t.Fatalf("linked data pools = %#v", group.LinkedDataPools)
	}
	use := group.LinkedDataPools[0]
	if use.Dataset != "customers" || use.PoolID != poolID || use.PoolName != "Customers" || use.RowCount != 2 || len(use.Columns) != 1 || use.Columns[0] != "customer_id" {
		t.Fatalf("linked data pool use = %#v", use)
	}
	source := group.script.DataSources[0]
	if source.IsDataPoolLink() || source.Name != "customers" || source.Strategy != "random" || !strings.Contains(source.InlineData, "C-100") || !strings.Contains(source.InlineData, "C-200") {
		t.Fatalf("compiled source = %#v", source)
	}
	if group.baseScript == nil || !group.baseScript.DataSources[0].IsDataPoolLink() {
		t.Fatalf("base script lost the link: %#v", group.baseScript)
	}
}

// A scenario binding with the dataset's name replaces the link, so the data
// pool the script links is not read.
func TestCreateTestBindingOverridesALink(t *testing.T) {
	server, store, scriptID, _ := seedLinkedScriptServer(t, "customer_id")
	now := time.Now().UTC()
	if err := store.SaveDataPool(&storage.SharedDataPool{ID: "pool-override", Name: "Override", ProjectID: storage.DefaultProjectID, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveDataPoolRow(&storage.SharedDataPoolRow{ID: "row-override", PoolID: "pool-override", Data: map[string]string{"customer_id": "O-1"}, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	created, err := server.runner.CreateTest(linkedRunRequest(scriptID, storage.ScenarioDataPoolBinding{PoolID: "pool-override", Alias: "Customers", AccessMode: "read_only", SelectionStrategy: "sequential"}))
	if err != nil {
		t.Fatalf("CreateTest: %v", err)
	}
	group := created.Groups[0]
	if len(group.LinkedDataPools) != 0 || len(group.ReplacedScriptSources) != 1 {
		t.Fatalf("linked=%#v replaced=%#v", group.LinkedDataPools, group.ReplacedScriptSources)
	}
	for _, source := range group.script.DataSources {
		if source.IsDataPoolLink() || strings.Contains(source.InlineData, "C-100") {
			t.Fatalf("the link's own data pool was used: %#v", group.script.DataSources)
		}
	}
}

func TestCreateTestRefusesALinkItCannotServe(t *testing.T) {
	t.Run("column the data pool does not have", func(t *testing.T) {
		server, _, scriptID, _ := seedLinkedScriptServer(t, "email")
		if _, err := server.runner.CreateTest(linkedRunRequest(scriptID)); err == nil || !strings.Contains(err.Error(), `reads the column "email", which the data pool "Customers" does not have`) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("declared column no row fills", func(t *testing.T) {
		server, _, scriptID, _ := seedLinkedScriptServer(t, "tier")
		if _, err := server.runner.CreateTest(linkedRunRequest(scriptID)); err == nil || !strings.Contains(err.Error(), `no row has a value for "tier" yet`) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("case differs", func(t *testing.T) {
		server, _, scriptID, _ := seedLinkedScriptServer(t, "Customer_ID")
		if _, err := server.runner.CreateTest(linkedRunRequest(scriptID)); err == nil || !strings.Contains(err.Error(), `spells it "customer_id"`) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("archived", func(t *testing.T) {
		server, store, scriptID, poolID := seedLinkedScriptServer(t, "customer_id")
		pool, err := store.GetDataPool(poolID)
		if err != nil {
			t.Fatal(err)
		}
		archivedAt := time.Now().UTC()
		pool.ArchivedAt = &archivedAt
		if err := store.SaveDataPool(pool); err != nil {
			t.Fatal(err)
		}
		if _, err := server.runner.CreateTest(linkedRunRequest(scriptID)); err == nil || !strings.Contains(err.Error(), `links the data pool "Customers", which is archived`) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("no active rows", func(t *testing.T) {
		server, store, scriptID, _ := seedLinkedScriptServer(t, "customer_id")
		for _, id := range []string{"row-C-100", "row-C-200"} {
			if err := store.DeleteDataPoolRow(id); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := server.runner.CreateTest(linkedRunRequest(scriptID)); err == nil || !strings.Contains(err.Error(), "has no active rows") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("must be chosen again", func(t *testing.T) {
		server, _, scriptID, _ := seedLinkedScriptServer(t, "customer_id")
		stored, ok := server.runner.GetScript(scriptID)
		if !ok {
			t.Fatal("script missing")
		}
		unresolved := cloneScriptDefinition(stored.Script)
		unresolved.DataSources[0].PoolID = ""
		if _, _, err := server.runner.UpdateScriptDurable(scriptID, unresolved); err != nil {
			t.Fatal(err)
		}
		if _, err := server.runner.CreateTest(linkedRunRequest(scriptID)); err == nil || !strings.Contains(err.Error(), "must be chosen again") {
			t.Fatalf("err = %v", err)
		}
	})
}

// A revision recompiles from the base script, which keeps the link. It reuses
// the rows its source test copied, so editing the data pool afterwards does
// not change what the revision runs.
func TestRevisionReusesTheRowsItsSourceCopied(t *testing.T) {
	server, store, scriptID, poolID := seedLinkedScriptServer(t, "customer_id")
	source, err := server.runner.CreateTest(linkedRunRequest(scriptID))
	if err != nil {
		t.Fatalf("CreateTest: %v", err)
	}
	now := time.Now().UTC()
	if err := store.SaveDataPoolRow(&storage.SharedDataPoolRow{ID: "row-late", PoolID: poolID, Data: map[string]string{"customer_id": "C-LATE"}, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	index := 0
	iterations := 3
	revision, err := server.runner.CreateTest(CreateTestRequest{Name: "Linked revision", RevisionSourceTestID: source.ID, Duration: "1m",
		Groups: []CreateGroupEntry{{ScriptID: scriptID, VUsers: 1, Iterations: &iterations, RevisionSourceGroupIndex: &index}}})
	if err != nil {
		t.Fatalf("revision: %v", err)
	}
	group := revision.Groups[0]
	if len(group.LinkedDataPools) != 1 || group.LinkedDataPools[0].RowCount != 2 {
		t.Fatalf("revision linked data pools = %#v", group.LinkedDataPools)
	}
	if data := group.script.DataSources[0].InlineData; strings.Contains(data, "C-LATE") || !strings.Contains(data, "C-100") {
		t.Fatalf("revision read the data pool again: %q", data)
	}
}

// Replay reads a bounded sample from the start of each linked data pool and
// checks the data pool's project itself.
func TestReplayResolvesLinksToABoundedSample(t *testing.T) {
	_, store, scriptID, poolID := seedLinkedScriptServer(t, "customer_id")
	script, err := store.GetScript(scriptID)
	if err != nil {
		t.Fatal(err)
	}
	resolved, warnings, issues := resolveReplayDataPoolLinks(store, script)
	if len(issues) != 0 || len(warnings) != 0 || resolved.DataSources[0].IsDataPoolLink() || !strings.Contains(resolved.DataSources[0].InlineData, "C-200") {
		t.Fatalf("resolved=%#v warnings=%v issues=%v", resolved.DataSources, warnings, issues)
	}
	if !script.DataSources[0].IsDataPoolLink() {
		t.Fatal("replay resolution changed the caller's script")
	}

	rows, _, truncated, err := replayDataPoolSample(store, poolID, 1, replayLinkedByteBudget)
	if err != nil || len(rows) != 1 || !truncated || rows[0].Data["customer_id"] != "C-100" {
		t.Fatalf("sample rows=%#v truncated=%v err=%v", rows, truncated, err)
	}
	if rows, _, truncated, err := replayDataPoolSample(store, poolID, replayLinkedRowLimit, 1); err != nil || len(rows) != 0 || !truncated {
		t.Fatalf("byte budget: rows=%#v truncated=%v err=%v", rows, truncated, err)
	}

	foreign := cloneScriptDefinition(script)
	foreign.ProjectID = "another-project"
	if _, _, issues := resolveReplayDataPoolLinks(store, foreign); len(issues) != 1 || !strings.Contains(issues[0], "not in this project") {
		t.Fatalf("draft in another project: %v", issues)
	}
	missingColumn := cloneScriptDefinition(script)
	missingColumn.Actions[0].Target = "/{{data.customers.email}}"
	if _, _, issues := resolveReplayDataPoolLinks(store, missingColumn); len(issues) != 1 || !strings.Contains(issues[0], `"email"`) {
		t.Fatalf("missing column: %v", issues)
	}
}

// Effective inputs shows a link as the script layer's data pool, with the
// columns its rows hold, and an error for a column it lacks.
func TestEffectiveInputsDescribesALink(t *testing.T) {
	_, store, scriptID, poolID := seedLinkedScriptServer(t, "customer_id")
	script, err := store.GetScript(scriptID)
	if err != nil {
		t.Fatal(err)
	}
	link := script.DataSources[0]
	var need EffectiveDataNeed
	available, issues := evaluateDataPoolLinkNeed(newDataPoolShapeCache(store), storage.DefaultProjectID, "group", link, []string{"customer_id", "tier"}, &need, nil)
	if need.PoolName != "Customers" || len(available) != 1 || available[0] != "customer_id" {
		t.Fatalf("need=%#v available=%v", need, available)
	}
	if len(issues) != 1 || issues[0].Code != effectiveInputsIssueLinkMissCol || !strings.Contains(issues[0].Message, `no row has a value for "tier"`) || issues[0].Layer != "script" {
		t.Fatalf("issues = %#v", issues)
	}
	if _, issues := evaluateDataPoolLinkNeed(newDataPoolShapeCache(store), "another-project", "group", link, nil, &need, nil); len(issues) != 1 || issues[0].Code != effectiveInputsIssueLinkMissing {
		t.Fatalf("foreign project issues = %#v", issues)
	}
	link.PoolID = ""
	if _, issues := evaluateDataPoolLinkNeed(newDataPoolShapeCache(store), storage.DefaultProjectID, "group", link, nil, &need, nil); len(issues) != 1 || issues[0].Code != effectiveInputsIssueLinkUnresolved {
		t.Fatalf("unresolved issues = %#v", issues)
	}

	// A created test shows the rows it copied, not the data pool's state now,
	// and judges the columns the script reads against those rows.
	frozen := &LinkedDataPoolUse{Dataset: "customers", PoolID: poolID, PoolName: "Customers then", Columns: []string{"customer_id", "region"}, EmptyColumns: []string{"region"}}
	var frozenNeed EffectiveDataNeed
	available, issues = evaluateDataPoolLinkNeed(nil, storage.DefaultProjectID, "group", script.DataSources[0], []string{"customer_id", "region"}, &frozenNeed, frozen)
	if frozenNeed.PoolName != "Customers then" || len(available) != 1 || available[0] != "customer_id" || len(issues) != 1 || !strings.Contains(issues[0].Message, `no row has a value for "region"`) {
		t.Fatalf("frozen need=%#v available=%v issues=%#v", frozenNeed, available, issues)
	}
}

// A binding that replaces a script dataset names the replaced dataset's type,
// so a view can say it overrides the script's data pool rather than its own
// rows, also for a created test whose replaced datasets are recorded.
func TestEffectiveInputsNamesTheTypeOfAReplacedScriptDataset(t *testing.T) {
	_, store, scriptID, _ := seedLinkedScriptServer(t, "customer_id")
	script, err := store.GetScript(scriptID)
	if err != nil {
		t.Fatal(err)
	}
	script.DataSources = append(script.DataSources, dsl.DataSource{Name: "orders", Type: "csv", Strategy: "sequential", FirstRowHeader: true, InlineData: "id\n1"})
	script.Actions[0].Target = "/customers/{{data.customers.customer_id}}/{{data.orders.id}}"
	bindings := []layeredDataBinding{
		{layer: parameterPatchLayerScenario, binding: storage.ScenarioDataPoolBinding{Alias: "customers", PoolID: "pool-linked", AccessMode: "read_only", SelectionStrategy: "sequential"}},
		{layer: parameterPatchLayerScenario, binding: storage.ScenarioDataPoolBinding{Alias: "orders", PoolID: "pool-linked", AccessMode: "read_only", SelectionStrategy: "sequential"}},
	}
	for name, replaced := range map[string]map[string]string{"editable": nil, "created test": {"customers": "data_pool", "orders": "csv"}} {
		needs, _ := evaluateBindingDataNeeds(store, storage.DefaultProjectID, "group", script, script.Parameters, bindings, nil, replaced, false, true, dataPoolLinkMode{})
		types := map[string]string{}
		for _, need := range needs {
			if !need.ReplacesScriptSource {
				t.Fatalf("%s: %s does not replace the script dataset: %#v", name, need.Alias, need)
			}
			types[need.Alias] = need.ReplacedSourceType
		}
		if types["customers"] != dsl.DataSourceTypeDataPool || types["orders"] != "csv" {
			t.Fatalf("%s: replaced types = %v", name, types)
		}
	}
	// Without a binding nothing is replaced, so no type is named.
	needs, _ := evaluateBindingDataNeeds(store, storage.DefaultProjectID, "group", script, script.Parameters, nil, nil, nil, false, true, dataPoolLinkMode{skip: true})
	for _, need := range needs {
		if need.ReplacedSourceType != "" {
			t.Fatalf("unbound need names a replaced type: %#v", need)
		}
	}
}

// A created test with no base script has lost the dataset its binding
// replaced; the type it recorded at creation still names a link.
func TestCreatedTestRecordsTheTypeOfTheDatasetItsBindingReplaced(t *testing.T) {
	server, store, scriptID, _ := seedLinkedScriptServer(t, "customer_id")
	override := storage.ScenarioDataPoolBinding{Alias: "customers", PoolID: "pool-linked", AccessMode: "read_only", SelectionStrategy: "sequential"}
	created, err := server.runner.CreateTest(linkedRunRequest(scriptID, override))
	if err != nil {
		t.Fatalf("CreateTest: %v", err)
	}
	group := created.Groups[0]
	if len(group.ReplacedScriptSources) != 1 || group.ReplacedScriptSourceTypes["customers"] != dsl.DataSourceTypeDataPool {
		t.Fatalf("replaced = %v types = %v", group.ReplacedScriptSources, group.ReplacedScriptSourceTypes)
	}
	// The record survives storage, and effective inputs uses it without a base script.
	restored := decodeStoredGroups(encodeStoredGroups(created.Groups))
	if restored[0].ReplacedScriptSourceTypes["customers"] != dsl.DataSourceTypeDataPool {
		t.Fatalf("restored types = %v", restored[0].ReplacedScriptSourceTypes)
	}
	restored[0].baseScript = nil
	groups, _, err := (*TestRunner)(nil).evaluateManagedTestGroupsInputs(storage.DefaultProjectID, restored, []storage.ScenarioDataPoolBinding{override}, nil, store, false)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, need := range groups[0].Data {
		if need.Alias == "customers" {
			found = true
			if !need.ReplacesScriptSource || need.ReplacedSourceType != dsl.DataSourceTypeDataPool {
				t.Fatalf("need = %#v", need)
			}
		}
	}
	if !found {
		t.Fatalf("no customers need: %#v", groups[0].Data)
	}
	if types := replacedDataSourceTypes([]dsl.DataSource{{Name: "Users", Type: " CSV "}, {Name: "kept", Type: "csv"}}, []string{"users"}); len(types) != 1 || types["users"] != "csv" {
		t.Fatalf("types = %v", types)
	}
}

// A client may name a new data pool's id, so a retry after a lost answer can
// tell whether its first attempt created it: the id must be a UUID, and an id
// already in use is refused with a conflict, never overwritten.
func TestCreateDataPoolTakesAClientIDOnce(t *testing.T) {
	server, store := newRuntimeOverrideTestServer(t)
	id := "6f1c9a52-3b7e-4c1d-9a0e-2f4b8d6c1e7a"
	body := map[string]any{"id": id, "name": "Promoted users", "project_id": storage.DefaultProjectID, "columns": []string{"email"}}
	w := serveLinkTestJSON(t, server, http.MethodPost, "/api/v1/data-pools", body)
	if w.Code != http.StatusCreated || !strings.Contains(w.Body.String(), id) {
		t.Fatalf("create with a client id: %d %s", w.Code, w.Body)
	}
	// The dashboard's baseline for a create whose answer was lost: updated_at
	// equal to created_at, and rows revision 0, until anyone changes it.
	var answered struct {
		CreatedAt string `json:"created_at"`
		UpdatedAt string `json:"updated_at"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &answered); err != nil || answered.CreatedAt == "" || answered.CreatedAt != answered.UpdatedAt {
		t.Fatalf("created data pool times = %+v, %v; want updated_at equal to created_at", answered, err)
	}
	if stored, err := store.GetDataPool(id); err != nil || !stored.UpdatedAt.Equal(stored.CreatedAt) {
		t.Fatalf("stored data pool = %#v, %v; want updated_at equal to created_at", stored, err)
	}
	if revision, _, err := store.(dataPoolRowsPageStateReader).DataPoolRowsPageState(id); err != nil || revision != "0" {
		t.Fatalf("a new data pool's rows revision = %q, %v; want 0", revision, err)
	}
	if err := store.SaveDataPoolRow(&storage.SharedDataPoolRow{ID: "row-1", PoolID: id, Data: map[string]string{"email": "a@example.test"}, CreatedAt: time.Now(), UpdatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	// The retry: refused, and the data pool (and its rows) as it was.
	retry := map[string]any{"id": id, "name": "Overwritten", "project_id": storage.DefaultProjectID, "columns": []string{"other"}}
	w = serveLinkTestJSON(t, server, http.MethodPost, "/api/v1/data-pools", retry)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"code":"data_pool_id_exists"`) {
		t.Fatalf("create with an id in use: %d %s", w.Code, w.Body)
	}
	pool, err := store.GetDataPool(id)
	if err != nil || pool.Name != "Promoted users" || fmt.Sprint(pool.Columns) != "[email]" {
		t.Fatalf("pool after the refused retry = %#v, %v", pool, err)
	}
	if rows, err := store.ListDataPoolRows(id); err != nil || len(rows) != 1 {
		t.Fatalf("rows after the refused retry = %d, %v", len(rows), err)
	}
	if w := serveLinkTestJSON(t, server, http.MethodPost, "/api/v1/data-pools", map[string]any{"id": "pool-1", "name": "Bad id"}); w.Code != http.StatusBadRequest {
		t.Fatalf("create with a non-UUID id: %d %s", w.Code, w.Body)
	}
	// Without an id the controller still names it.
	if w := serveLinkTestJSON(t, server, http.MethodPost, "/api/v1/data-pools", map[string]any{"name": "Server named", "project_id": storage.DefaultProjectID}); w.Code != http.StatusCreated {
		t.Fatalf("create without an id: %d %s", w.Code, w.Body)
	}
}

// A delete refused because something uses the data pool is a conflict with a
// stable code, whether a scenario binds it or a script links it.
func TestDeleteDataPoolInUseIsAConflict(t *testing.T) {
	server, store := newRuntimeOverrideTestServer(t)
	now := time.Now().UTC()
	if err := store.SaveDataPool(&storage.SharedDataPool{ID: "pool-bound", Name: "Bound", ProjectID: storage.DefaultProjectID, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveScenario(&storage.Scenario{ID: "binding-scenario", Name: "Binds", Duration: "1m", CreatedAt: now, UpdatedAt: now}, nil); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveScenarioDataPoolBindings("binding-scenario", []storage.ScenarioDataPoolBinding{{ID: "binding-1", ScenarioID: "binding-scenario", PoolID: "pool-bound", Alias: "users", AccessMode: "read_only", SelectionStrategy: "sequential"}}); err != nil {
		t.Fatal(err)
	}
	w := serveLinkTestJSON(t, server, http.MethodDelete, "/api/v1/data-pools/pool-bound", nil)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"code":"data_pool_in_use"`) || !strings.Contains(w.Body.String(), "bound to one or more scenarios") {
		t.Fatalf("delete a bound pool: %d %s", w.Code, w.Body)
	}
	if !errors.Is(store.DeleteDataPool("pool-bound"), storage.ErrDataPoolInUse) {
		t.Fatal("the storage refusal is not ErrDataPoolInUse")
	}
}

// syntheticRowPager serves a data pool of total rows page by page, without
// storing them: row i has id and, from row late on, a late column.
type syntheticRowPager struct {
	total, late int
	calls       int
}

func (p *syntheticRowPager) GetDataPool(string) (*storage.SharedDataPool, error) { return nil, nil }
func (p *syntheticRowPager) ListDataPoolRows(string) ([]*storage.SharedDataPoolRow, error) {
	return nil, errors.New("the scan must page")
}
func (p *syntheticRowPager) ListDataPoolRowsPageAfter(_, afterKey, _ string, limit int) ([]*storage.SharedDataPoolRow, string, error) {
	p.calls++
	start := 0
	if afterKey != "" {
		start, _ = strconv.Atoi(afterKey)
	}
	var page []*storage.SharedDataPoolRow
	for i := start; i < p.total && len(page) < limit; i++ {
		data := map[string]string{"id": strconv.Itoa(i)}
		if p.late > 0 && i >= p.late {
			data["late"] = "x"
		}
		page = append(page, &storage.SharedDataPoolRow{ID: fmt.Sprintf("row-%06d", i), Data: data})
	}
	return page, strconv.Itoa(start + len(page)), nil
}

// The scan reads up to replayLinkedScanLimit rows: a data pool of exactly
// that many is complete, one more row makes it partial, and a column only
// rows past the limit carry is not reported.
func TestRunColumnScanIsCompleteAtTheLimitAndPartialPastIt(t *testing.T) {
	pool := &storage.SharedDataPool{ID: "pool-big", Columns: []string{"id"}}
	exact, err := scanDataPoolRunColumns(&syntheticRowPager{total: replayLinkedScanLimit}, pool)
	if err != nil {
		t.Fatal(err)
	}
	if !exact.Complete || exact.ScannedRows != replayLinkedScanLimit || exact.ActiveRows != replayLinkedScanLimit {
		t.Fatalf("exact = %+v", exact)
	}
	past, err := scanDataPoolRunColumns(&syntheticRowPager{total: replayLinkedScanLimit + 1, late: replayLinkedScanLimit}, pool)
	if err != nil {
		t.Fatal(err)
	}
	if past.Complete || past.ScannedRows != replayLinkedScanLimit || fmt.Sprint(past.Columns) != "[id]" {
		t.Fatalf("past = %+v", past)
	}
	small := &syntheticRowPager{total: 3, late: 1}
	got, err := scanDataPoolRunColumns(small, pool)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Complete || fmt.Sprint(got.Columns) != "[id late]" || fmt.Sprint(got.EmptyColumns) != "[]" || small.calls != 1 {
		t.Fatalf("small = %+v calls=%d", got, small.calls)
	}
}

// A data pool read can report what a run reads of its columns: declared
// columns and active rows' keys, the columns no active row fills, and the
// active row count, by the rules test creation applies.
func TestDataPoolDetailReportsRunColumns(t *testing.T) {
	server, store := newRuntimeOverrideTestServer(t)
	now := time.Now().UTC()
	pool := &storage.SharedDataPool{ID: "pool-run-columns", Name: "Accounts", ProjectID: storage.DefaultProjectID, Columns: []string{"id", "declared_only"}, CreatedAt: now, UpdatedAt: now}
	if err := store.SaveDataPool(pool); err != nil {
		t.Fatal(err)
	}
	rows := []storage.SharedDataPoolRow{
		{ID: "r1", Data: map[string]string{"id": "1", "tier": ""}, Status: "ready"},
		{ID: "r2", Data: map[string]string{"id": "2", "late": "x"}},
		{ID: "r3", Data: map[string]string{"id": "3", "skipped": "y"}, Status: " Disabled "},
	}
	for i, row := range rows {
		row := row
		row.PoolID = pool.ID
		row.CreatedAt = now.Add(time.Duration(i) * time.Millisecond)
		row.UpdatedAt = now
		if err := store.SaveDataPoolRow(&row); err != nil {
			t.Fatal(err)
		}
	}
	read := func(query string) dataPoolDetailResponse {
		w := serveLinkTestJSON(t, server, http.MethodGet, "/api/v1/data-pools/"+pool.ID+query, nil)
		if w.Code != http.StatusOK {
			t.Fatalf("GET %s: %d %s", query, w.Code, w.Body.String())
		}
		var response dataPoolDetailResponse
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		return response
	}
	if plain := read("?limit=1"); plain.RunColumns != nil {
		t.Fatalf("run columns without asking: %#v", plain.RunColumns)
	}
	got := read("?limit=1&run_columns=true").RunColumns
	if got == nil {
		t.Fatal("no run columns")
	}
	if fmt.Sprint(got.Columns) != "[id declared_only late tier]" || fmt.Sprint(got.RowColumns) != "[id late tier]" ||
		fmt.Sprint(got.EmptyColumns) != "[declared_only tier]" || got.ActiveRows != 2 || got.ScannedRows != 3 || !got.Complete {
		t.Fatalf("run columns = %#v", got)
	}
	// The same answers the runtime gives for these rows.
	all, err := store.ListDataPoolRows(pool.ID)
	if err != nil {
		t.Fatal(err)
	}
	active := activeDataPoolRows(all)
	runtimeColumns, _ := dataPoolRowColumns(active)
	if fmt.Sprint(runtimeColumns) != fmt.Sprint(got.RowColumns) || fmt.Sprint(emptyDataPoolColumns(active, pool.Columns)) != fmt.Sprint(got.EmptyColumns) {
		t.Fatalf("runtime columns %v / empty %v differ from %#v", runtimeColumns, emptyDataPoolColumns(active, pool.Columns), got)
	}
}

// Load-model validation reports a link it cannot serve as a blocked item, as
// it does for bindings, and does not fail the whole validation.
func TestLoadModelValidationReportsLinkProblemsAsItems(t *testing.T) {
	_, store, scriptID, _ := seedLinkedScriptServer(t, "email")
	script, err := store.GetScript(scriptID)
	if err != nil {
		t.Fatal(err)
	}
	items, _ := validateLoadModelDataSources(store, storage.DefaultProjectID, nil, []TestGroup{{Name: "linked", VUsers: 1, script: script}}, nil, false)
	found := false
	for _, item := range items {
		if item.Status == "blocked" && strings.Contains(item.Summary, `"email"`) {
			found = true
		}
	}
	if !found {
		t.Fatalf("items = %#v", items)
	}
}

// A stored test keeps the rows it copied and the record of where they came
// from, so a controller that restarts or takes over runs the same data.
func TestStoredTestKeepsItsCopiedLinkedRows(t *testing.T) {
	server, _, scriptID, _ := seedLinkedScriptServer(t, "customer_id")
	created, err := server.runner.CreateTest(linkedRunRequest(scriptID))
	if err != nil {
		t.Fatalf("CreateTest: %v", err)
	}
	restored := decodeStoredGroups(encodeStoredGroups(created.Groups))
	if len(restored) != 1 || len(restored[0].LinkedDataPools) != 1 || restored[0].LinkedDataPools[0].RowCount != 2 {
		t.Fatalf("restored linked data pools = %#v", restored)
	}
	if source := restored[0].script.DataSources[0]; source.IsDataPoolLink() || !strings.Contains(source.InlineData, "C-100") {
		t.Fatalf("restored runtime source = %#v", source)
	}
	if !restored[0].baseScript.DataSources[0].IsDataPoolLink() {
		t.Fatal("restored base script lost the link")
	}
}

// A replay of a script that links a data pool sends the data pool's first row.
func TestReplayOfALinkedScriptReadsTheDataPool(t *testing.T) {
	var targets []string
	protocolName := registerReplayAPIProtocol(t, func(action *protocol.Action) (*protocol.Result, error) {
		targets = append(targets, action.Target)
		return &protocol.Result{Success: true, StatusCode: 200}, nil
	})
	store, err := storage.NewSQLiteStore(t.TempDir() + "/apexload.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	now := time.Now().UTC()
	if err := store.SaveDataPool(&storage.SharedDataPool{ID: "pool-replay", Name: "Customers", ProjectID: storage.DefaultProjectID, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveDataPoolRow(&storage.SharedDataPoolRow{ID: "row-replay", PoolID: "pool-replay", Data: map[string]string{"customer_id": "C-100"}, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	server := NewServer(ServerConfig{Store: store, MaxConcurrent: 2, Addr: ":8080"})
	script := &dsl.Script{
		ID: "script-replay-linked", Name: "Replay linked", Protocol: protocolName, Version: "1.0.0", ProjectID: storage.DefaultProjectID,
		Config:      dsl.ScriptConfig{BaseURL: "https://example.com"},
		Actions:     []dsl.Action{{Name: "lookup", Type: "GET", Method: "GET", Target: "/customers/{{data.customers.customer_id}}"}},
		DataSources: []dsl.DataSource{{Name: "customers", Type: dsl.DataSourceTypeDataPool, PoolID: "pool-replay", PoolName: "Customers"}},
	}
	if _, err := server.runner.StoreScriptDurable(script); err != nil {
		t.Fatalf("StoreScriptDurable: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/scripts/"+script.ID+"/replay", bytes.NewReader([]byte(`{}`)))
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	server.mux.ServeHTTP(resp, req)
	if resp.Code != http.StatusOK {
		t.Fatalf("replay: %d %s", resp.Code, resp.Body.String())
	}
	if len(targets) != 1 || targets[0] != "/customers/C-100" {
		t.Fatalf("targets = %v", targets)
	}
	// The preflight says which rows the replay read, for the debugger to show.
	if !strings.Contains(resp.Body.String(), `"id":"linked-data-pool:customers"`) || !strings.Contains(resp.Body.String(), `Replay reads all 1 row of the data pool \"Customers\".`) {
		t.Fatalf("replay preflight lacks the data pool check: %s", resp.Body.String())
	}
}

// A column every row leaves blank (as CSV import stores an empty cell) is a
// column with no value yet: runs that read it are refused.
func TestCreateTestRefusesALinkedColumnEveryRowLeavesBlank(t *testing.T) {
	server, store, scriptID, poolID := seedLinkedScriptServer(t, "region")
	now := time.Now().UTC()
	for i, id := range []string{"C-100", "C-200"} {
		if err := store.SaveDataPoolRow(&storage.SharedDataPoolRow{ID: "row-" + id, PoolID: poolID, Data: map[string]string{"customer_id": id, "region": " "}, CreatedAt: now.Add(time.Duration(i) * time.Millisecond), UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := server.runner.CreateTest(linkedRunRequest(scriptID)); err == nil || !strings.Contains(err.Error(), `no row has a value for "region" yet`) {
		t.Fatalf("err = %v", err)
	}
}

// Saving a scenario judges only its bindings: a script's broken link (here an
// archived data pool) never blocks it, because the link is checked when a
// test is created or a replay starts.
func TestScenarioBindingCheckIgnoresTheScriptsOwnLinks(t *testing.T) {
	_, store, scriptID, poolID := seedLinkedScriptServer(t, "customer_id")
	pool, err := store.GetDataPool(poolID)
	if err != nil {
		t.Fatal(err)
	}
	archivedAt := time.Now().UTC()
	pool.ArchivedAt = &archivedAt
	if err := store.SaveDataPool(pool); err != nil {
		t.Fatal(err)
	}
	script, err := store.GetScript(scriptID)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := store.SaveDataPool(&storage.SharedDataPool{ID: "pool-accounts", Name: "Accounts", ProjectID: storage.DefaultProjectID, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	issues, err := checkScenarioBindingReplacement(store, storage.DefaultProjectID, "group", script, script.Parameters, []storage.ScenarioDataPoolBinding{{PoolID: "pool-accounts", Alias: "accounts", AccessMode: "read_only", SelectionStrategy: "sequential"}})
	if err != nil {
		t.Fatalf("the script's archived link blocked a binding check: %v", err)
	}
	for _, issue := range issues {
		if strings.HasPrefix(issue.Code, "data_pool_link_") {
			t.Fatalf("binding check reported a link issue: %#v", issue)
		}
	}
}

// A revision that adds a group reads the rows its source copied for the same
// data pool, so every group of the revision runs the same data.
func TestRevisionNewGroupReadsTheRowsTheSourceCopied(t *testing.T) {
	server, store, scriptID, poolID := seedLinkedScriptServer(t, "customer_id")
	source, err := server.runner.CreateTest(linkedRunRequest(scriptID))
	if err != nil {
		t.Fatalf("CreateTest: %v", err)
	}
	now := time.Now().UTC()
	if err := store.SaveDataPoolRow(&storage.SharedDataPoolRow{ID: "row-late", PoolID: poolID, Data: map[string]string{"customer_id": "C-LATE"}, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	index := 0
	revision, err := server.runner.CreateTest(CreateTestRequest{Name: "Linked revision", RevisionSourceTestID: source.ID, Duration: "1m",
		Groups: []CreateGroupEntry{{ScriptID: scriptID, VUsers: 1, RevisionSourceGroupIndex: &index}, {Name: "Second", ScriptID: scriptID, VUsers: 1, RevisionNewGroup: true}}})
	if err != nil {
		t.Fatalf("revision: %v", err)
	}
	if len(revision.Groups) != 2 {
		t.Fatalf("groups = %d", len(revision.Groups))
	}
	added := revision.Groups[1]
	if len(added.LinkedDataPools) != 1 || added.LinkedDataPools[0].RowCount != 2 || strings.Contains(added.script.DataSources[0].InlineData, "C-LATE") {
		t.Fatalf("new group read the data pool again: %#v %q", added.LinkedDataPools, added.script.DataSources[0].InlineData)
	}
}

// Two links share the replay's byte budget fairly: each is read.
func TestReplayGivesEachLinkAShareOfTheBudget(t *testing.T) {
	_, store, scriptID, _ := seedLinkedScriptServer(t, "customer_id")
	now := time.Now().UTC()
	if err := store.SaveDataPool(&storage.SharedDataPool{ID: "pool-orders", Name: "Orders", ProjectID: storage.DefaultProjectID, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 700; i++ {
		if err := store.SaveDataPoolRow(&storage.SharedDataPoolRow{ID: "order-" + strings.Repeat("0", 4-len(itoa(i))) + itoa(i), PoolID: "pool-orders", Data: map[string]string{"order_id": "O-" + itoa(i)}, CreatedAt: now.Add(time.Duration(i) * time.Microsecond), UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	script, err := store.GetScript(scriptID)
	if err != nil {
		t.Fatal(err)
	}
	script.DataSources = append(script.DataSources, dsl.DataSource{Name: "orders", Type: dsl.DataSourceTypeDataPool, PoolID: "pool-orders"})
	resolved, warnings, issues := resolveReplayDataPoolLinks(store, script)
	if len(issues) != 0 || len(warnings) != 0 {
		t.Fatalf("warnings=%v issues=%v", warnings, issues)
	}
	// The second data pool spans two pages of the keyset pager.
	if lines := strings.Count(resolved.DataSources[1].InlineData, "\n"); lines < 701 {
		t.Fatalf("orders sample has %d lines, want every row and the header", lines)
	}
}

// A pre-start parameter edit may not make a parameter read a column the
// test's copied rows lack.
func TestParameterEditRechecksLinkedColumns(t *testing.T) {
	server, store, scriptID, _ := seedLinkedScriptServer(t, "customer_id")
	script, err := store.GetScript(scriptID)
	if err != nil {
		t.Fatal(err)
	}
	script.Parameters = []dsl.Parameter{{Name: "customer", Type: "file", DataSource: "customers", Column: "customer_id", Selection: "sequential", Update: "each_iteration"}}
	if _, _, err := server.runner.UpdateScriptDurable(scriptID, script); err != nil {
		t.Fatal(err)
	}
	request := linkedRunRequest(scriptID)
	request.Groups[0].Name = "Buyers"
	created, err := server.runner.CreateTest(request)
	if err != nil {
		t.Fatalf("CreateTest: %v", err)
	}
	view, err := server.runner.GetTestGroupParametersView(created.ID, "Buyers")
	if err != nil {
		t.Fatal(err)
	}
	edited := cloneScriptParameters(view.Parameters)
	edited[0].Column = "email"
	if _, err := server.runner.UpdateTestGroupParameters(created.ID, "Buyers", view.Revision, edited); err == nil || !strings.Contains(err.Error(), `"email", which the rows this test copied`) {
		t.Fatalf("err = %v", err)
	}
}

func itoa(i int) string {
	return strconv.Itoa(i)
}

// The budget check mirrors the engine: 50 MiB per dataset, and the header
// counted as a record and its cells as values.
func TestLinkedDataBudgetMirrorsTheEngine(t *testing.T) {
	limits := engine.DataLimits()
	big := dsl.DataSource{Name: "customers", Type: "csv", InlineData: strings.Repeat("x", int(limits.SourceBytes)+1)}
	use := LinkedDataPoolUse{Dataset: "customers", PoolName: "Customers", RowCount: 1, Columns: []string{"id"}}
	if err := checkDataSourceBudget([]dsl.DataSource{big}, []LinkedDataPoolUse{use}); err == nil || !strings.Contains(err.Error(), "MiB, the most a run reads from one dataset") {
		t.Fatalf("per-dataset bytes: %v", err)
	}
	small := dsl.DataSource{Name: "customers", Type: "csv", InlineData: "id\n1\n"}
	atRecords := LinkedDataPoolUse{Dataset: "customers", PoolName: "Customers", RowCount: limits.Records, Columns: []string{"id"}}
	if err := checkDataSourceBudget([]dsl.DataSource{small}, []LinkedDataPoolUse{atRecords}); err == nil || !strings.Contains(err.Error(), "rows") {
		t.Fatalf("header counted as a record: %v", err)
	}
	fits := LinkedDataPoolUse{Dataset: "customers", PoolName: "Customers", RowCount: limits.Records - 1, Columns: []string{"id"}}
	if err := checkDataSourceBudget([]dsl.DataSource{small}, []LinkedDataPoolUse{fits}); err != nil {
		t.Fatalf("data that fits: %v", err)
	}
}

// The column check looks every spelling up exactly, as the engine does: a
// list parameter's column must match even when a step spells it otherwise.
func TestLinkedColumnCheckUsesEverySpelling(t *testing.T) {
	script := &dsl.Script{
		Actions:    []dsl.Action{{Name: "a", Type: "GET", Target: "/{{data.users.Email}}"}},
		Parameters: []dsl.Parameter{{Name: "who", Type: "list", DataSource: "users", Column: "email"}},
	}
	use := LinkedDataPoolUse{Dataset: "users", PoolName: "Users", Columns: []string{"Email"}}
	if err := validateLinkedDataPoolColumns(script, []LinkedDataPoolUse{use}); err == nil || !strings.Contains(err.Error(), `"email"`) {
		t.Fatalf("err = %v", err)
	}
}

// A wide data pool with sparse rows writes a cell for every column, so the
// replay sample is measured as CSV and trimmed to its share: of the replay's
// bytes, and of the values the engine parses for one replay. What replay
// hands the engine, the engine loads.
func TestReplayTrimsAWideSampleToItsShare(t *testing.T) {
	_, store, scriptID, _ := seedLinkedScriptServer(t, "customer_id")
	now := time.Now().UTC()
	columns := make([]string, 1000)
	for i := range columns {
		columns[i] = "c" + itoa(i)
	}
	if err := store.SaveDataPool(&storage.SharedDataPool{ID: "pool-wide", Name: "Wide", ProjectID: storage.DefaultProjectID, Columns: columns, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	// Each row carries one of 1,000 columns, so the estimate stays small
	// while the CSV, with a cell for every column, is about 6 MB and holds
	// 6 million values: three times what the engine parses from a dataset.
	rows := make([]*storage.SharedDataPoolRow, 6000)
	for i := range rows {
		rows[i] = &storage.SharedDataPoolRow{ID: "wide-" + itoa(100000+i), PoolID: "pool-wide", Data: map[string]string{"c" + itoa(i%1000): "v", "id": itoa(i)}, CreatedAt: now.Add(time.Duration(i) * time.Microsecond), UpdatedAt: now}
	}
	bulk, ok := store.(interface {
		BulkReplaceDataPoolRows(string, []*storage.SharedDataPoolRow, bool) error
	})
	if !ok {
		t.Fatal("store has no bulk row write")
	}
	if err := bulk.BulkReplaceDataPoolRows("pool-wide", rows, true); err != nil {
		t.Fatal(err)
	}
	script, err := store.GetScript(scriptID)
	if err != nil {
		t.Fatal(err)
	}
	// Two links: each gets half of the replay's 8 MiB.
	script.DataSources = append(script.DataSources, dsl.DataSource{Name: "wide", Type: dsl.DataSourceTypeDataPool, PoolID: "pool-wide"})
	script.Actions = append(script.Actions, dsl.Action{Name: "wide", Type: "GET", Method: "GET", Target: "/{{data.wide.id}}"})
	resolved, warnings, issues := resolveReplayDataPoolLinks(store, script)
	if len(issues) != 0 {
		t.Fatalf("issues = %v", issues)
	}
	share := replayLinkedByteBudget / 2
	wide := resolved.DataSources[1]
	if got := len(wide.InlineData); got > share || got == 0 {
		t.Fatalf("sample CSV is %d bytes, want 1..%d", got, share)
	}
	// Two links: each also gets half of the values a replay may parse.
	cellShare := engine.DataLimits().Cells / 2
	sampled := engineRows(t, wide)
	if cells := int64(len(sampled)+1) * int64(len(wide.Columns)); cells > cellShare || len(sampled) < 900 {
		t.Fatalf("sample has %d rows of %d columns (%d values), want the most that fit %d values", len(sampled), len(wide.Columns), cells, cellShare)
	}
	if want := `"wide": replay used the first ` + groupThousands(itoa(len(sampled))) + ` of 6,000 rows`; len(warnings) != 1 || !strings.Contains(warnings[0], want) {
		t.Fatalf("warnings = %v, want %q", warnings, want)
	}
	if _, err := engine.NewDataProvider(resolved.DataSources); err != nil {
		t.Fatalf("engine could not load the replay's datasets: %v", err)
	}
}

// Replay reads active rows past disabled ones: the store skips inactive rows
// itself, so a data pool whose first 50,000 stored rows are all disabled
// still replays, as a run of it would.
func TestReplayReadsActiveRowsPastDisabledOnes(t *testing.T) {
	_, store, scriptID, poolID := seedLinkedScriptServer(t, "customer_id")
	seedRowsWithStatuses(t, store, poolID, replayLinkedScanLimit, 10)
	script, err := store.GetScript(scriptID)
	if err != nil {
		t.Fatal(err)
	}
	resolved, warnings, issues := resolveReplayDataPoolLinks(store, script)
	if len(issues) != 0 || len(warnings) != 0 {
		t.Fatalf("warnings=%v issues=%v", warnings, issues)
	}
	data := resolved.DataSources[0].InlineData
	if strings.Contains(data, "C-0\n") || !strings.Contains(data, "C-"+itoa(replayLinkedScanLimit)) || strings.Count(data, "\n") != 11 {
		t.Fatalf("sample = %q, want the 10 active rows and the header", data)
	}
}

// seedRowsWithStatuses replaces a data pool's rows with disabled rows and,
// after them, active ones.
func seedRowsWithStatuses(t *testing.T, store storage.Store, poolID string, disabled, active int) {
	t.Helper()
	now := time.Now().UTC()
	rows := make([]*storage.SharedDataPoolRow, disabled+active)
	for i := range rows {
		status := "disabled"
		if i >= disabled {
			status = "active"
		}
		rows[i] = &storage.SharedDataPoolRow{ID: "scan-" + itoa(1000000+i), PoolID: poolID, Data: map[string]string{"customer_id": "C-" + itoa(i)}, Status: status, CreatedAt: now.Add(time.Duration(i) * time.Microsecond), UpdatedAt: now}
	}
	bulk := store.(interface {
		BulkReplaceDataPoolRows(string, []*storage.SharedDataPoolRow, bool) error
	})
	if err := bulk.BulkReplaceDataPoolRows(poolID, rows, true); err != nil {
		t.Fatal(err)
	}
}

// pagerOnlyStore hides the store's active-row pager, as a store that can only
// page every row does.
type pagerOnlyStore struct {
	inner storage.Store
}

func (s pagerOnlyStore) GetDataPool(id string) (*storage.SharedDataPool, error) {
	return s.inner.GetDataPool(id)
}

func (s pagerOnlyStore) ListDataPoolRows(poolID string) ([]*storage.SharedDataPoolRow, error) {
	return s.inner.ListDataPoolRows(poolID)
}

func (s pagerOnlyStore) ListDataPoolRowsPageAfter(poolID, afterKey, afterID string, limit int) ([]*storage.SharedDataPoolRow, string, error) {
	return s.inner.(dataPoolRowPager).ListDataPoolRowsPageAfter(poolID, afterKey, afterID, limit)
}

// A store that cannot skip inactive rows is scanned for at most 50,000 rows;
// when none of them is active replay says so, rather than blaming the size
// of a row.
func TestReplaySaysWhenItFindsNoActiveRowInItsScan(t *testing.T) {
	_, store, scriptID, poolID := seedLinkedScriptServer(t, "customer_id")
	seedRowsWithStatuses(t, store, poolID, replayLinkedScanLimit, 10)
	script, err := store.GetScript(scriptID)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, issues := resolveReplayDataPoolLinks(pagerOnlyStore{inner: store}, script); len(issues) != 1 || !strings.Contains(issues[0], "replay read 50,000 rows of the data pool") {
		t.Fatalf("issues = %v", issues)
	}
}

// A data pool of exactly 50,000 stored rows, all read, is not a sample: the
// scan limit alone does not mean rows were left out.
func TestReplayScanOfExactlyTheLimitIsNotTruncated(t *testing.T) {
	_, store, _, poolID := seedLinkedScriptServer(t, "customer_id")
	seedRowsWithStatuses(t, store, poolID, replayLinkedScanLimit-1, 1)
	rows, _, truncated, scanCapped, err := replayDataPoolSampleWithScan(pagerOnlyStore{inner: store}, poolID, replayLinkedRowLimit, replayLinkedByteBudget)
	if err != nil || len(rows) != 1 || truncated || scanCapped {
		t.Fatalf("rows=%d truncated=%v scanCapped=%v err=%v", len(rows), truncated, scanCapped, err)
	}
	// One more stored row past the limit does make the scan a cap.
	seedRowsWithStatuses(t, store, poolID, replayLinkedScanLimit, 1)
	if _, _, truncated, scanCapped, err := replayDataPoolSampleWithScan(pagerOnlyStore{inner: store}, poolID, replayLinkedRowLimit, replayLinkedByteBudget); err != nil || !truncated || !scanCapped {
		t.Fatalf("past the limit: truncated=%v scanCapped=%v err=%v", truncated, scanCapped, err)
	}
}

// Rows whose values hold the text "[REDACTED]" are data a replay reads, not
// masked script secrets: the replay is not refused for them.
func TestReplayOfLinkedRowsHoldingRedactedText(t *testing.T) {
	var targets []string
	protocolName := registerReplayAPIProtocol(t, func(action *protocol.Action) (*protocol.Result, error) {
		targets = append(targets, action.Target)
		return &protocol.Result{Success: true, StatusCode: 200}, nil
	})
	store, err := storage.NewSQLiteStore(t.TempDir() + "/apexload.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	now := time.Now().UTC()
	if err := store.SaveDataPool(&storage.SharedDataPool{ID: "pool-redacted", Name: "Notes", ProjectID: storage.DefaultProjectID, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveDataPoolRow(&storage.SharedDataPoolRow{ID: "row-redacted", PoolID: "pool-redacted", Data: map[string]string{"note": "[REDACTED]"}, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	server := NewServer(ServerConfig{Store: store, MaxConcurrent: 2, Addr: ":8080"})
	script := &dsl.Script{
		ID: "script-redacted-rows", Name: "Redacted rows", Protocol: protocolName, Version: "1.0.0", ProjectID: storage.DefaultProjectID,
		Config:      dsl.ScriptConfig{BaseURL: "https://example.com"},
		Actions:     []dsl.Action{{Name: "note", Type: "GET", Method: "GET", Target: "/notes/{{data.notes.note}}"}},
		DataSources: []dsl.DataSource{{Name: "notes", Type: dsl.DataSourceTypeDataPool, PoolID: "pool-redacted"}},
	}
	if _, err := server.runner.StoreScriptDurable(script); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/scripts/"+script.ID+"/replay", bytes.NewReader([]byte(`{}`)))
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	server.mux.ServeHTTP(resp, req)
	if resp.Code != http.StatusOK || len(targets) != 1 {
		t.Fatalf("replay: %d %s targets=%v", resp.Code, resp.Body.String(), targets)
	}
}

// Active rows that carry no columns get their own reason, not "try again".
func TestLinkedDataPoolWithColumnlessRows(t *testing.T) {
	_, store, scriptID, poolID := seedLinkedScriptServer(t, "customer_id")
	now := time.Now().UTC()
	bulk := store.(interface {
		BulkReplaceDataPoolRows(string, []*storage.SharedDataPoolRow, bool) error
	})
	if err := bulk.BulkReplaceDataPoolRows(poolID, []*storage.SharedDataPoolRow{{ID: "row-empty", PoolID: poolID, Data: map[string]string{}, CreatedAt: now, UpdatedAt: now}}, true); err != nil {
		t.Fatal(err)
	}
	script, err := store.GetScript(scriptID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := materializeDataPool(store, poolID, storage.DefaultProjectID); !errors.Is(err, errDataPoolRowsNoColumns) {
		t.Fatalf("materialize: %v", err)
	}
	if _, _, issues := resolveReplayDataPoolLinks(store, script); len(issues) != 1 || !strings.Contains(issues[0], "has active rows with no columns") {
		t.Fatalf("issues = %v", issues)
	}
}

// An id another project holds is answered as any taken id: the same 409,
// never naming the project, and that data pool is left as it was.
func TestCreateDataPoolIDTakenElsewhereIsNotNamed(t *testing.T) {
	server, store := newRuntimeOverrideTestServer(t)
	now := time.Now().UTC()
	if err := store.SaveProject(&storage.Project{ID: "other-project", Name: "Other", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	id := "0b0e7f2a-6a51-4c43-8d2f-5c3c1a9e2b71"
	if err := store.SaveDataPool(&storage.SharedDataPool{ID: id, Name: "Theirs", ProjectID: "other-project"}); err != nil {
		t.Fatal(err)
	}
	w := serveLinkTestJSON(t, server, http.MethodPost, "/api/v1/data-pools", map[string]any{"id": id, "name": "Mine", "project_id": storage.DefaultProjectID})
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"code":"data_pool_id_exists"`) || strings.Contains(w.Body.String(), "other-project") {
		t.Fatalf("create with an id another project holds: %d %s", w.Code, w.Body)
	}
	if pool, err := store.GetDataPool(id); err != nil || pool.Name != "Theirs" || pool.ProjectID != "other-project" {
		t.Fatalf("the other project's data pool = %#v, %v", pool, err)
	}
}

// An import may name the data pool as the client read it: its updated_at
// and its rows revision. A data pool changed since is refused with 409
// data_pool_changed and keeps its rows.
func TestImportDataPoolRowsPreconditions(t *testing.T) {
	server, store, pool := newImportExportTestServer(t)
	stored, err := store.GetDataPool(pool.ID)
	if err != nil {
		t.Fatal(err)
	}
	readAt := stored.UpdatedAt.Format(time.RFC3339Nano)
	revision, _, err := store.DataPoolRowsPageState(pool.ID)
	if err != nil {
		t.Fatal(err)
	}
	serve := func(params map[string]string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		server.mux.ServeHTTP(w, newDataPoolImportRequestWithFilename(t, pool.ID, params, "rows.csv", "email\na@example.test\n"))
		return w
	}
	// Someone adds a row after the client read the data pool.
	if err := store.SaveDataPoolRow(&storage.SharedDataPoolRow{ID: "row-theirs", PoolID: pool.ID, Data: map[string]string{"email": "theirs@example.test"}}); err != nil {
		t.Fatal(err)
	}
	if w := serve(map[string]string{"mode": "replace", "if_rows_revision": revision}); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"code":"data_pool_changed"`) {
		t.Fatalf("import over rows added since the read: %d %s", w.Code, w.Body)
	}
	if rows, err := store.ListDataPoolRows(pool.ID); err != nil || len(rows) != 1 || rows[0].ID != "row-theirs" {
		t.Fatalf("rows after the refused import = %v, %v", rows, err)
	}
	// Someone renames it after the client read it.
	renamed := *stored
	renamed.Name = "Renamed"
	if err := store.SaveDataPool(&renamed); err != nil {
		t.Fatal(err)
	}
	if w := serve(map[string]string{"mode": "replace", "if_updated_at": readAt}); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"code":"data_pool_changed"`) {
		t.Fatalf("import into a data pool renamed since the read: %d %s", w.Code, w.Body)
	}
	if w := serve(map[string]string{"mode": "replace", "if_columns": `["other"]`}); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"code":"data_pool_changed"`) {
		t.Fatalf("import expecting other columns: %d %s", w.Code, w.Body)
	}
	if w := serve(map[string]string{"mode": "replace", "if_updated_at": "yesterday"}); w.Code != http.StatusBadRequest {
		t.Fatalf("import with an unreadable if_updated_at: %d %s", w.Code, w.Body)
	}
	// As read now: the import goes ahead.
	current, err := store.GetDataPool(pool.ID)
	if err != nil {
		t.Fatal(err)
	}
	revision, _, err = store.DataPoolRowsPageState(pool.ID)
	if err != nil {
		t.Fatal(err)
	}
	if w := serve(map[string]string{"mode": "replace", "if_updated_at": current.UpdatedAt.Format(time.RFC3339Nano), "if_rows_revision": revision}); w.Code != http.StatusOK {
		t.Fatalf("import into the data pool as read: %d %s", w.Code, w.Body)
	}
}

// A delete may name the data pool as the caller left it; the controller
// deletes it only while it is exactly so (409 data_pool_changed otherwise),
// and a delete without them works as before.
func TestDeleteDataPoolPreconditions(t *testing.T) {
	server, store := newRuntimeOverrideTestServer(t)
	id := "4e2d1c0b-9a8f-4e7d-b6c5-a4f3e2d1c0b9"
	w := serveLinkTestJSON(t, server, http.MethodPost, "/api/v1/data-pools", map[string]any{"id": id, "name": "Conditional", "project_id": storage.DefaultProjectID, "columns": []string{"email"}})
	if w.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	var created struct {
		UpdatedAt string `json:"updated_at"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	at := url.QueryEscape(created.UpdatedAt)
	columns := url.QueryEscape(`["email"]`)
	del := func(query string) *httptest.ResponseRecorder {
		return serveLinkTestJSON(t, server, http.MethodDelete, "/api/v1/data-pools/"+id+query, nil)
	}
	if w := del("?if_updated_at=" + at + "&if_rows_revision=0&if_columns=" + url.QueryEscape(`["email","tier"]`)); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"code":"data_pool_changed"`) {
		t.Fatalf("delete expecting other columns: %d %s", w.Code, w.Body)
	}
	if w := del("?if_rows_revision=1"); w.Code != http.StatusConflict {
		t.Fatalf("delete expecting another rows revision: %d %s", w.Code, w.Body)
	}
	if w := del("?if_columns=email"); w.Code != http.StatusBadRequest {
		t.Fatalf("delete with unreadable if_columns: %d %s", w.Code, w.Body)
	}
	if _, err := store.GetDataPool(id); err != nil {
		t.Fatalf("a refused delete removed the data pool: %v", err)
	}
	if w := del("?if_updated_at=" + at + "&if_rows_revision=0&if_columns=" + columns); w.Code != http.StatusOK {
		t.Fatalf("delete of the data pool as left: %d %s", w.Code, w.Body)
	}
	if _, err := store.GetDataPool(id); err == nil {
		t.Fatal("the data pool is still there after its delete")
	}
	// Without preconditions: deleted as before.
	if w := serveLinkTestJSON(t, server, http.MethodPost, "/api/v1/data-pools", map[string]any{"name": "Plain", "project_id": storage.DefaultProjectID}); w.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	} else {
		var plain struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &plain)
		if w := del(""); w.Code != http.StatusOK {
			t.Fatalf("unconditional delete of a gone data pool: %d %s", w.Code, w.Body)
		}
		if w := serveLinkTestJSON(t, server, http.MethodDelete, "/api/v1/data-pools/"+plain.ID, nil); w.Code != http.StatusOK {
			t.Fatalf("unconditional delete: %d %s", w.Code, w.Body)
		}
	}
}

// fxInputsReplaceBetweenPagesStore is a real SQLite store that replaces the
// data pool's rows right after the first active-row page is read, as a
// concurrent editor's replace import would; replaces says how many times.
type fxInputsReplaceBetweenPagesStore struct {
	*storage.SQLiteStore
	t        *testing.T
	poolID   string
	calls    int
	replaces int
	replaced bool
	newRows  func(round int) []*storage.SharedDataPoolRow
}

// ListActiveDataPoolRowsPageAfter replaces the rows once per read, before
// its second page.
func (s *fxInputsReplaceBetweenPagesStore) ListActiveDataPoolRowsPageAfter(poolID, afterKey, afterID string, limit int) (storage.ActiveDataPoolRowsPage, error) {
	s.calls++
	if afterKey == "" && afterID == "" {
		s.replaced = false
	} else if !s.replaced && s.replaces > 0 {
		s.replaced = true
		s.replaces--
		if err := s.SQLiteStore.BulkReplaceDataPoolRows(s.poolID, s.newRows(s.replaces), true); err != nil {
			s.t.Fatalf("replace: %v", err)
		}
	}
	return s.SQLiteStore.ListActiveDataPoolRowsPageAfter(poolID, afterKey, afterID, limit)
}

func fxInputsPoolRows(poolID, prefix, column string, n int) []*storage.SharedDataPoolRow {
	now := time.Now().UTC()
	rows := make([]*storage.SharedDataPoolRow, n)
	for i := range rows {
		rows[i] = &storage.SharedDataPoolRow{ID: prefix + strconv.Itoa(100000+i), PoolID: poolID, Data: map[string]string{column: prefix + strconv.Itoa(i)}, Status: "active", CreatedAt: now, UpdatedAt: now}
	}
	return rows
}

func fxInputsReplacingStore(t *testing.T, replaces int) *fxInputsReplaceBetweenPagesStore {
	t.Helper()
	store, err := storage.NewSQLiteStore(t.TempDir() + "/apexload.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	now := time.Now().UTC()
	if err := store.SaveDataPool(&storage.SharedDataPool{ID: "pool-versions", Name: "Customers", ProjectID: storage.DefaultProjectID, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := store.BulkReplaceDataPoolRows("pool-versions", fxInputsPoolRows("pool-versions", "old-", "old_col", 1200), true); err != nil {
		t.Fatal(err)
	}
	return &fxInputsReplaceBetweenPagesStore{SQLiteStore: store, t: t, poolID: "pool-versions", replaces: replaces, newRows: func(round int) []*storage.SharedDataPoolRow {
		return fxInputsPoolRows("pool-versions", fmt.Sprintf("new%d-", round), fmt.Sprintf("new%d_col", round), 1200)
	}}
}

// A replay's sample of a data pool comes from one version of its rows: a
// replace landing between two page reads is not sampled as old rows followed
// by new ones (a CSV header that is the union of both versions); the sample
// is read again from the new version.
func TestReplayPoolSampleReadsOneVersionOfThePool(t *testing.T) {
	store := fxInputsReplacingStore(t, 1)
	sample := readReplayPoolSample(store, "pool-versions", storage.DefaultProjectID, replayLinkedByteBudget)
	if store.replaces != 0 {
		t.Fatalf("the replace never ran between pages (pager calls = %d)", store.calls)
	}
	if sample.failure != nil {
		t.Fatalf("replay sample failure = %v, want the new version read", sample.failure)
	}
	if strings.Contains(sample.inlineData, "old-") || !strings.Contains(sample.inlineData, "new0-") {
		header := strings.SplitN(sample.inlineData, "\n", 2)[0]
		t.Fatalf("replay sample is not the new version alone: columns=%v header=%q rows=%d", sample.columns, header, sample.rows)
	}
}

// Rows that keep changing on every read are refused rather than sampled
// across versions.
func TestReplayPoolSampleRefusesRowsThatKeepChanging(t *testing.T) {
	store := fxInputsReplacingStore(t, replayDataPoolSampleAttempts)
	sample := readReplayPoolSample(store, "pool-versions", storage.DefaultProjectID, replayLinkedByteBudget)
	if !errors.Is(sample.failure, errDataPoolRowsUnreadable) {
		t.Fatalf("replay sample failure = %v (columns %v), want %v", sample.failure, sample.columns, errDataPoolRowsUnreadable)
	}
}
