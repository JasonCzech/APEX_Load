package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/storage"
)

// countingPoolStore counts the data pool reads a caller makes, and can fail
// row reads.
type countingPoolStore struct {
	inner      storage.Store
	mu         sync.Mutex
	gets       map[string]int
	lists      map[string]int
	pages      map[string]int
	countCalls int
	listErr    error
	// countOverride, when set, is the active-row count reported.
	countOverride *int
	// countErr, when set, fails the active-row count.
	countErr error
}

func newCountingPoolStore(inner storage.Store) *countingPoolStore {
	return &countingPoolStore{inner: inner, gets: map[string]int{}, lists: map[string]int{}, pages: map[string]int{}}
}

func (s *countingPoolStore) GetDataPool(id string) (*storage.SharedDataPool, error) {
	s.mu.Lock()
	s.gets[id]++
	s.mu.Unlock()
	return s.inner.GetDataPool(id)
}

func (s *countingPoolStore) ListDataPoolRows(poolID string) ([]*storage.SharedDataPoolRow, error) {
	s.mu.Lock()
	s.lists[poolID]++
	listErr := s.listErr
	s.mu.Unlock()
	if listErr != nil {
		return nil, listErr
	}
	return s.inner.ListDataPoolRows(poolID)
}

func (s *countingPoolStore) ListActiveDataPoolRowsPageAfter(poolID, afterKey, afterID string, limit int) (storage.ActiveDataPoolRowsPage, error) {
	s.mu.Lock()
	s.pages[poolID]++
	listErr := s.listErr
	s.mu.Unlock()
	if listErr != nil {
		return storage.ActiveDataPoolRowsPage{}, listErr
	}
	return s.inner.(activeDataPoolRowPager).ListActiveDataPoolRowsPageAfter(poolID, afterKey, afterID, limit)
}

func (s *countingPoolStore) CountActiveDataPoolRows(poolID string) (int, error) {
	s.mu.Lock()
	s.countCalls++
	countErr := s.countErr
	s.mu.Unlock()
	if countErr != nil {
		return 0, countErr
	}
	if s.countOverride != nil {
		return *s.countOverride, nil
	}
	return s.inner.(activeDataPoolRowPager).CountActiveDataPoolRows(poolID)
}

func (s *countingPoolStore) counts(poolID string) (gets, lists, pages int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.gets[poolID], s.lists[poolID], s.pages[poolID]
}

// saveTestDataPool stores a data pool in the default project with rows in
// order.
func saveTestDataPool(t *testing.T, store storage.Store, id, name string, columns []string, rows ...map[string]string) {
	t.Helper()
	now := time.Now().UTC()
	if err := store.SaveDataPool(&storage.SharedDataPool{ID: id, Name: name, ProjectID: storage.DefaultProjectID, Columns: columns, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	for i, data := range rows {
		if err := store.SaveDataPoolRow(&storage.SharedDataPoolRow{ID: id + "-row-" + itoa(i), PoolID: id, Data: data, CreatedAt: now.Add(time.Duration(i) * time.Millisecond), UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
}

// storeLinkedScript stores a script whose actions read the given templates
// and whose datasets are the given sources.
func storeLinkedScript(t *testing.T, server *Server, id string, sources []dsl.DataSource, targets ...string) string {
	t.Helper()
	script := httpScript(id, id)
	script.ProjectID = storage.DefaultProjectID
	script.Actions = nil
	for i, target := range targets {
		script.Actions = append(script.Actions, dsl.Action{Name: "step-" + itoa(i), Type: "request", Method: "GET", Target: target})
	}
	script.DataSources = sources
	if _, err := server.runner.StoreScriptDurable(script); err != nil {
		t.Fatalf("StoreScriptDurable: %v", err)
	}
	return script.ID
}

func engineRows(t *testing.T, source dsl.DataSource) []map[string]string {
	t.Helper()
	provider, err := engine.NewDataProvider([]dsl.DataSource{source})
	if err != nil {
		t.Fatalf("engine could not load %q: %v", source.Name, err)
	}
	return provider.GetAllRows(source.Name)
}

func compiledSource(t *testing.T, group TestGroup, name string) dsl.DataSource {
	t.Helper()
	for _, source := range group.script.DataSources {
		if strings.EqualFold(source.Name, name) {
			return source
		}
	}
	t.Fatalf("compiled script has no dataset %q: %#v", name, group.script.DataSources)
	return dsl.DataSource{}
}

// A value holding tabs stays one value: the CSV a data pool becomes states its
// comma delimiter, so the engine does not guess tab from the content.
func TestDataPoolRowsWithTabsRunTheirOwnValues(t *testing.T) {
	cases := map[string][]map[string]string{
		"single column": {{"body": "a\tb"}, {"body": "c"}},
		"multi column":  {{"id": "1", "body": "<a>\t<b>\t<c>\t</c>"}, {"id": "2", "body": "x"}},
	}
	for name, rows := range cases {
		t.Run(name, func(t *testing.T) {
			stored := make([]*storage.SharedDataPoolRow, len(rows))
			for i, data := range rows {
				stored[i] = &storage.SharedDataPoolRow{ID: itoa(i), Data: data}
			}
			inline, columns, err := inlineCSVFromDataPoolRows(stored)
			if err != nil {
				t.Fatal(err)
			}
			source := dataPoolCSVSource("d", "sequential", inline, columns)
			if delimiter := dsl.ResolveDataSourceDelimiter(source, inline); delimiter != ',' {
				t.Fatalf("delimiter = %q", delimiter)
			}
			got := engineRows(t, source)
			if len(got) != len(rows) || got[0]["body"] != rows[0]["body"] {
				t.Fatalf("engine rows = %#v, want %#v", got, rows)
			}
		})
	}

	server, store := newRuntimeOverrideTestServer(t)
	saveTestDataPool(t, store, "pool-tabs", "Tabbed", nil, map[string]string{"body": "a\tb"}, map[string]string{"body": "c\td"})
	saveTestDataPool(t, store, "pool-tabs-wide", "Tabbed wide", nil, map[string]string{"id": "1", "body": "<a>\t<b>\t<c>\t</c>"})
	linked := storeLinkedScript(t, server, "script-tabs-link", []dsl.DataSource{{Name: "notes", Type: dsl.DataSourceTypeDataPool, PoolID: "pool-tabs"}}, "/{{data.notes.body}}")
	created, err := server.runner.CreateTest(linkedRunRequest(linked))
	if err != nil {
		t.Fatalf("CreateTest (link): %v", err)
	}
	if got := engineRows(t, compiledSource(t, created.Groups[0], "notes")); len(got) != 2 || got[0]["body"] != "a\tb" || got[1]["body"] != "c\td" {
		t.Fatalf("linked rows = %#v", got)
	}
	bound := storeLinkedScript(t, server, "script-tabs-binding", nil, "/{{data.wide.body}}")
	created, err = server.runner.CreateTest(linkedRunRequest(bound, storage.ScenarioDataPoolBinding{PoolID: "pool-tabs-wide", Alias: "wide", AccessMode: "read_only", SelectionStrategy: "sequential"}))
	if err != nil {
		t.Fatalf("CreateTest (binding): %v", err)
	}
	if got := engineRows(t, compiledSource(t, created.Groups[0], "wide")); len(got) != 1 || got[0]["body"] != "<a>\t<b>\t<c>\t</c>" || got[0]["id"] != "1" {
		t.Fatalf("bound rows = %#v", got)
	}
}

// A single-column row with a blank value is still a row: the count the test
// records is the count the run reads.
func TestBlankSingleColumnRowsSurvive(t *testing.T) {
	stored := []*storage.SharedDataPoolRow{{ID: "1", Data: map[string]string{"v": "a"}}, {ID: "2", Data: map[string]string{"v": ""}}, {ID: "3", Data: map[string]string{"v": "b"}}}
	inline, columns, err := inlineCSVFromDataPoolRows(stored)
	if err != nil {
		t.Fatal(err)
	}
	if got := engineRows(t, dataPoolCSVSource("d", "sequential", inline, columns)); len(got) != 3 || got[1]["v"] != "" || got[2]["v"] != "b" {
		t.Fatalf("engine rows = %#v from %q", got, inline)
	}

	server, store := newRuntimeOverrideTestServer(t)
	saveTestDataPool(t, store, "pool-blank", "Blank", nil, map[string]string{"v": "a"}, map[string]string{"v": ""}, map[string]string{"v": "b"})
	scriptID := storeLinkedScript(t, server, "script-blank", []dsl.DataSource{{Name: "vals", Type: dsl.DataSourceTypeDataPool, PoolID: "pool-blank"}}, "/{{data.vals.v}}")
	created, err := server.runner.CreateTest(linkedRunRequest(scriptID))
	if err != nil {
		t.Fatalf("CreateTest: %v", err)
	}
	group := created.Groups[0]
	if rows := engineRows(t, compiledSource(t, group, "vals")); len(group.LinkedDataPools) != 1 || group.LinkedDataPools[0].RowCount != len(rows) || len(rows) != 3 {
		t.Fatalf("recorded %#v, engine reads %d rows", group.LinkedDataPools, len(rows))
	}
}

func bigInlineScript(id string, sizes ...int) *dsl.Script {
	script := httpScript(id, id)
	script.ProjectID = storage.DefaultProjectID
	for i, size := range sizes {
		name := "big" + itoa(i)
		script.DataSources = append(script.DataSources, dsl.DataSource{Name: name, Type: "csv", FirstRowHeader: true, Delimiter: ",", InlineData: "v\n" + strings.Repeat("x", size) + "\n"})
		script.Actions = append(script.Actions, dsl.Action{Name: name, Type: "request", Method: "GET", Target: "/{{data." + name + ".v}}"})
	}
	return script
}

// A compiled script that carries data pool rows and is larger than a load
// generator accepts (APEXLOAD_GENERATOR_SCRIPT_CACHE_MAX_BYTES, here lowered
// to 1 MiB) is refused when the test is created and in load-model
// validation. A script with no data pool rows is dispatched as before.
func TestCompiledScriptOverTheGeneratorLimitIsRefused(t *testing.T) {
	t.Setenv("APEXLOAD_GENERATOR_SCRIPT_CACHE_MAX_BYTES", "1048576")
	if err := checkGeneratorScriptBudget(httpScript("small", "small")); err != nil {
		t.Fatalf("small script: %v", err)
	}
	if err := checkGeneratorScriptBudget(bigInlineScript("script-big", 1<<20)); err == nil || !strings.Contains(err.Error(), "more than the 1.0 MiB a load generator accepts") {
		t.Fatalf("big script: %v", err)
	}
	t.Run("the limit follows the generators' setting", func(t *testing.T) {
		t.Setenv("APEXLOAD_GENERATOR_SCRIPT_CACHE_MAX_BYTES", "4194304")
		if err := checkGeneratorScriptBudget(bigInlineScript("script-big", 1<<20)); err != nil {
			t.Fatalf("raised limit: %v", err)
		}
	})

	server, store := newRuntimeOverrideTestServer(t)
	saveTestDataPool(t, store, "pool-wide-rows", "Wide rows", nil, map[string]string{"blob": strings.Repeat("x", 3<<19)})
	linkedID := storeLinkedScript(t, server, "script-wide-link", []dsl.DataSource{{Name: "wide", Type: dsl.DataSourceTypeDataPool, PoolID: "pool-wide-rows"}}, "/{{data.wide.blob}}")
	plain := bigInlineScript("script-big-inline", 3<<19)
	if _, err := server.runner.StoreScriptDurable(plain); err != nil {
		t.Fatalf("StoreScriptDurable: %v", err)
	}
	linked, _ := server.runner.GetScript(linkedID)

	items, _ := validateLoadModelDataSources(store, storage.DefaultProjectID, nil, []TestGroup{{Name: "linked", VUsers: 1, script: linked.Script}}, nil, true)
	if !loadModelItemContains(items, "blocked", "a load generator accepts") {
		t.Fatalf("load-model items = %#v", items)
	}
	if items, _ := validateLoadModelDataSources(store, storage.DefaultProjectID, nil, []TestGroup{{Name: "linked", VUsers: 1, script: linked.Script}}, nil, false); loadModelItemContains(items, "blocked", "a load generator accepts") {
		t.Fatalf("a controller that runs tests itself refused it: %#v", items)
	}
	if items, _ := validateLoadModelDataSources(store, storage.DefaultProjectID, nil, []TestGroup{{Name: "plain", VUsers: 1, script: plain}}, nil, true); loadModelItemContains(items, "blocked", "a load generator accepts") {
		t.Fatalf("a script without data pool rows was refused: %#v", items)
	}

	server.runner.mu.Lock()
	server.runner.execution = &distributedExecutionBackend{}
	server.runner.mu.Unlock()
	if _, err := server.runner.CreateTest(linkedRunRequest(linkedID)); err == nil || !strings.Contains(err.Error(), "a load generator accepts") {
		t.Fatalf("CreateTest (link): %v", err)
	}
	if _, err := server.runner.CreateTest(linkedRunRequest(plain.ID)); err != nil {
		t.Fatalf("CreateTest without data pool rows: %v", err)
	}
	// Bound rows count too.
	bound := storeLinkedScript(t, server, "script-wide-binding", nil, "/{{data.wide.blob}}")
	if _, err := server.runner.CreateTest(linkedRunRequest(bound, storage.ScenarioDataPoolBinding{PoolID: "pool-wide-rows", Alias: "wide", AccessMode: "read_only", SelectionStrategy: "sequential"})); err == nil || !strings.Contains(err.Error(), "a load generator accepts") {
		t.Fatalf("CreateTest (binding): %v", err)
	}
}

func loadModelItemContains(items []LoadModelValidationItem, status, text string) bool {
	for _, item := range items {
		if item.Status == status && strings.Contains(item.Summary, text) {
			return true
		}
	}
	return false
}

func csvOfRecords(records, columns int) string {
	var b strings.Builder
	for r := 0; r < records; r++ {
		for c := 0; c < columns; c++ {
			if c > 0 {
				b.WriteByte(',')
			}
			b.WriteByte('a')
		}
		b.WriteByte('\n')
	}
	return b.String()
}

// The aggregate limits count every dataset, inline ones and those copied from
// data pools, as the engine does.
func TestDataSourceBudgetAggregatesMirrorTheEngine(t *testing.T) {
	limits := engine.DataLimits()

	t.Run("sources", func(t *testing.T) {
		sources := make([]dsl.DataSource, limits.Sources+1)
		for i := range sources {
			sources[i] = dsl.DataSource{Name: "s" + itoa(i), Type: "csv", InlineData: "v\n1\n"}
		}
		if err := checkDataSourceBudget(sources, nil); err == nil || !strings.Contains(err.Error(), "number more than 128") {
			t.Fatalf("err = %v", err)
		}
		if err := checkDataSourceBudget(sources[:limits.Sources], nil); err != nil {
			t.Fatalf("at the limit: %v", err)
		}
	})

	t.Run("bytes", func(t *testing.T) {
		share := int(limits.InputBytes/3) + 1
		var sources []dsl.DataSource
		for i := 0; i < 3; i++ {
			sources = append(sources, dsl.DataSource{Name: "f" + itoa(i), Type: "file", InlineData: strings.Repeat("x", share)})
		}
		if err := checkDataSourceBudget(sources, nil); err == nil || !strings.Contains(err.Error(), "more than 128 MiB") {
			t.Fatalf("err = %v", err)
		}
		if err := checkDataSourceBudget(sources[:2], nil); err != nil {
			t.Fatalf("two thirds: %v", err)
		}
	})

	t.Run("cells", func(t *testing.T) {
		half := dsl.DataSource{Name: "a", Type: "csv", FirstRowHeader: true, Delimiter: ",", InlineData: csvOfRecords(500_001, 2)}
		other := half
		other.Name = "b"
		if err := checkDataSourceBudget([]dsl.DataSource{half, other}, nil); err == nil || !strings.Contains(err.Error(), "2000000 values") {
			t.Fatalf("inline only: %v", err)
		}
		if err := checkDataSourceBudget([]dsl.DataSource{half}, nil); err != nil {
			t.Fatalf("one fits: %v", err)
		}
		// A linked dataset and an inline one add up.
		linked := dsl.DataSource{Name: "linked", Type: "csv", FirstRowHeader: true, Delimiter: ",", InlineData: "id\n1\n"}
		use := LinkedDataPoolUse{Dataset: "linked", PoolName: "Linked", RowCount: 999_999, Columns: []string{"id"}}
		if err := checkDataSourceBudget([]dsl.DataSource{linked, half}, []LinkedDataPoolUse{use}); err == nil || !strings.Contains(err.Error(), "2000000 values") {
			t.Fatalf("linked and inline: %v", err)
		}
	})

	t.Run("a group with no link is checked at creation", func(t *testing.T) {
		server, _ := newRuntimeOverrideTestServer(t)
		script := httpScript("script-cells", "Cells")
		script.ProjectID = storage.DefaultProjectID
		for _, name := range []string{"a", "b"} {
			script.DataSources = append(script.DataSources, dsl.DataSource{Name: name, Type: "csv", FirstRowHeader: true, Delimiter: ",", InlineData: "x,y\n" + csvOfRecords(500_000, 2)})
		}
		if _, err := server.runner.StoreScriptDurable(script); err != nil {
			t.Fatalf("StoreScriptDurable: %v", err)
		}
		if _, err := server.runner.CreateTest(linkedRunRequest(script.ID)); err == nil || !strings.Contains(err.Error(), "2000000 values") {
			t.Fatalf("CreateTest: %v", err)
		}
	})
}

// Replay refuses more datasets than the engine reads before it reads any data
// pool, and reads a data pool once however many links name it.
func TestReplayBoundsItsDataPoolReads(t *testing.T) {
	_, store, scriptID, poolID := seedLinkedScriptServer(t, "customer_id")
	script, err := store.GetScript(scriptID)
	if err != nil {
		t.Fatal(err)
	}

	counting := newCountingPoolStore(store)
	tooMany := cloneScriptDefinition(script)
	for i := 0; i < engine.DataLimits().Sources; i++ {
		tooMany.DataSources = append(tooMany.DataSources, dsl.DataSource{Name: "extra" + itoa(i), Type: "csv", InlineData: "v\n1\n"})
	}
	resolution := resolveReplayDataPoolLinksDetailed(counting, tooMany)
	if len(resolution.issues) != 1 || !strings.Contains(resolution.issues[0], "more than the 128 a replay can read") {
		t.Fatalf("issues = %v", resolution.issues)
	}
	if gets, lists, pages := counting.counts(poolID); gets+lists+pages != 0 {
		t.Fatalf("read the data pool before refusing: gets=%d lists=%d pages=%d", gets, lists, pages)
	}

	twice := cloneScriptDefinition(script)
	twice.DataSources = append(twice.DataSources, dsl.DataSource{Name: "again", Type: dsl.DataSourceTypeDataPool, PoolID: poolID})
	resolution = resolveReplayDataPoolLinksDetailed(counting, twice)
	if len(resolution.issues) != 0 || len(resolution.checks) != 2 {
		t.Fatalf("issues=%v checks=%#v", resolution.issues, resolution.checks)
	}
	if gets, _, pages := counting.counts(poolID); gets != 1 || pages != 1 {
		t.Fatalf("data pool read %d times (%d pages), want once", gets, pages)
	}
	for _, check := range resolution.checks {
		if check.Status != "pass" || !strings.Contains(check.Detail, `Replay reads all 2 rows of the data pool "Customers"`) {
			t.Fatalf("check = %#v", check)
		}
	}
}

// A sampled replay says how many of the data pool's rows it used, and says so
// specifically for a for_each loop over the dataset and a parameter that
// starts past the sample; its preflight check carries the same facts.
func TestReplaySampleWarnings(t *testing.T) {
	_, store, scriptID, poolID := seedLinkedScriptServer(t, "customer_id")
	total := replayLinkedRowLimit + 5
	now := time.Now().UTC()
	rows := make([]*storage.SharedDataPoolRow, total)
	for i := range rows {
		rows[i] = &storage.SharedDataPoolRow{ID: "many-" + itoa(100000+i), PoolID: poolID, Data: map[string]string{"customer_id": "C-" + itoa(i)}, CreatedAt: now.Add(time.Duration(i) * time.Microsecond), UpdatedAt: now}
	}
	if err := store.(interface {
		BulkReplaceDataPoolRows(string, []*storage.SharedDataPoolRow, bool) error
	}).BulkReplaceDataPoolRows(poolID, rows, true); err != nil {
		t.Fatal(err)
	}
	script, err := store.GetScript(scriptID)
	if err != nil {
		t.Fatal(err)
	}
	script.Actions = append(script.Actions, dsl.Action{Name: "each", Type: "control_loop", Control: &dsl.ControlFlow{
		ForEach: &dsl.ForEachLoop{Source: "customers", Var: "row"},
		Steps:   []dsl.Action{{Name: "visit", Type: "request", Method: "GET", Target: "/{{var.row.customer_id}}"}},
	}})
	script.Parameters = []dsl.Parameter{
		{Name: "late", Type: "file", DataSource: "customers", Column: "customer_id", StartRow: replayLinkedRowLimit + 2},
		{Name: "early", Type: "file", DataSource: "customers", Column: "customer_id", StartRow: 3},
	}
	resolution := resolveReplayDataPoolLinksDetailed(store, script)
	if len(resolution.issues) != 0 {
		t.Fatalf("issues = %v", resolution.issues)
	}
	joined := strings.Join(resolution.warnings, "\n")
	for _, want := range []string{
		`replay used the first 10,000 of 10,005 rows of the data pool "Customers"`,
		`a for_each loop over it runs 10,000 times in replay, not once for each of the 10,005 rows`,
		`parameter "late" starts at row 10,002 of data source "customers", past the 10,000 rows`,
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("warnings %q lack %q", joined, want)
		}
	}
	if strings.Contains(joined, `"early"`) {
		t.Fatalf("a parameter inside the sample was warned about: %q", joined)
	}
	if len(resolution.checks) != 1 || resolution.checks[0].ID != "linked-data-pool:customers" || resolution.checks[0].Status != "warn" ||
		!strings.Contains(resolution.checks[0].Detail, "first 10,000 of 10,005 rows") || !strings.Contains(resolution.checks[0].Detail, "for_each") || !strings.Contains(resolution.checks[0].Detail, `"late"`) {
		t.Fatalf("checks = %#v", resolution.checks)
	}
}

// A test records the revision of the rows it copied, and keeps it through
// persistence and the archive.
func TestLinkedDataPoolUseRecordsTheRowsRevision(t *testing.T) {
	server, store, scriptID, poolID := seedLinkedScriptServer(t, "customer_id")
	created, err := server.runner.CreateTest(linkedRunRequest(scriptID))
	if err != nil {
		t.Fatalf("CreateTest: %v", err)
	}
	want, _, err := store.(interface {
		DataPoolRowsRevision(string) (string, int, error)
	}).DataPoolRowsRevision(poolID)
	if err != nil {
		t.Fatal(err)
	}
	use := created.Groups[0].LinkedDataPools[0]
	if use.RowsRevision == "" || use.RowsRevision != want {
		t.Fatalf("rows revision = %q, want %q", use.RowsRevision, want)
	}
	if restored := decodeStoredGroups(encodeStoredGroups(created.Groups)); restored[0].LinkedDataPools[0].RowsRevision != want {
		t.Fatalf("persisted rows revision = %#v", restored[0].LinkedDataPools)
	}
	encoded, err := json.Marshal(created.Groups[0])
	if err != nil || !strings.Contains(string(encoded), `"rows_revision":"`+want+`"`) {
		t.Fatalf("group JSON lacks the rows revision: %s (%v)", encoded, err)
	}
	if cloned := cloneLinkedDataPoolUses(created.Groups[0].LinkedDataPools); cloned[0].RowsRevision != want {
		t.Fatalf("clone lost the rows revision: %#v", cloned)
	}
}

// A data pool both bound and linked in one test is read once, so both read
// one snapshot of its rows.
func TestBoundAndLinkedDataPoolIsReadOnce(t *testing.T) {
	server, store, scriptID, poolID := seedLinkedScriptServer(t, "customer_id")
	stored, ok := server.runner.GetScript(scriptID)
	if !ok {
		t.Fatal("script missing")
	}
	script := cloneScriptDefinition(stored.Script)
	script.Actions = append(script.Actions, dsl.Action{Name: "accounts", Type: "request", Method: "GET", Target: "/accounts/{{data.accounts.customer_id}}"})
	if _, _, err := server.runner.UpdateScriptDurable(scriptID, script); err != nil {
		t.Fatal(err)
	}
	counting := newCountingPoolStore(store)
	server.runner.mu.Lock()
	server.runner.dataPoolStore = counting
	server.runner.mu.Unlock()
	created, err := server.runner.CreateTest(linkedRunRequest(scriptID, storage.ScenarioDataPoolBinding{PoolID: poolID, Alias: "accounts", AccessMode: "read_only", SelectionStrategy: "sequential"}))
	if err != nil {
		t.Fatalf("CreateTest: %v", err)
	}
	if _, lists, _ := counting.counts(poolID); lists != 1 {
		t.Fatalf("the data pool's rows were read %d times, want once", lists)
	}
	group := created.Groups[0]
	if compiledSource(t, group, "accounts").InlineData != compiledSource(t, group, "customers").InlineData {
		t.Fatal("the binding and the link read different rows")
	}
}

// A binding's data pool failure is worded in the family a link's uses.
func TestBindingDataPoolErrorsShareTheLinkWording(t *testing.T) {
	server, store, scriptID, _ := seedLinkedScriptServer(t, "customer_id")
	saveTestDataPool(t, store, "pool-archived-binding", "Old accounts", nil, map[string]string{"id": "1"})
	pool, err := store.GetDataPool("pool-archived-binding")
	if err != nil {
		t.Fatal(err)
	}
	archivedAt := time.Now().UTC()
	pool.ArchivedAt = &archivedAt
	if err := store.SaveDataPool(pool); err != nil {
		t.Fatal(err)
	}
	_, err = server.runner.buildSharedDataSourcesLocked([]storage.ScenarioDataPoolBinding{{PoolID: "pool-archived-binding", Alias: "accounts", AccessMode: "read_only", SelectionStrategy: "sequential"}}, newDataPoolLinkResolver(store, storage.DefaultProjectID))
	if err == nil || err.Error() != `data binding "accounts" binds the data pool "Old accounts", which is archived` {
		t.Fatalf("err = %v", err)
	}
	if _, err := server.runner.CreateTest(linkedRunRequest(scriptID, storage.ScenarioDataPoolBinding{PoolID: "pool-archived-binding", Alias: "accounts", AccessMode: "read_only", SelectionStrategy: "sequential"})); err == nil || !strings.Contains(err.Error(), "archived") {
		t.Fatalf("CreateTest: %v", err)
	}
}

func linkIssueCodes(response *EffectiveInputsResponse) []string {
	var codes []string
	for _, issue := range response.Issues {
		codes = append(codes, issue.Code)
	}
	return codes
}

// Effective inputs, through its real entry point: a link is the script
// layer's data pool, each problem has its code, and each data pool is read
// once per request.
func TestEffectiveInputsLinkCodesAndReads(t *testing.T) {
	server, store, scriptID, poolID := seedLinkedScriptServer(t, "customer_id")
	counting := newCountingPoolStore(store)
	request := EffectiveInputsRequest{ProjectID: storage.DefaultProjectID, Groups: []EffectiveInputsGroupRequest{{Name: "one", ScriptID: scriptID}, {Name: "two", ScriptID: scriptID}}}
	response, err := server.runner.EvaluateEffectiveInputs(request, counting)
	if err != nil {
		t.Fatalf("EvaluateEffectiveInputs: %v", err)
	}
	if len(response.Issues) != 0 {
		t.Fatalf("issues = %#v", response.Issues)
	}
	need := response.Groups[0].Data[0]
	if need.Alias != "customers" || need.Source != "data_pool" || need.Layer != "script" || need.PoolID != poolID || need.PoolName != "Customers" {
		t.Fatalf("need = %#v", need)
	}
	// One read of the rows for two groups, by page (the two rows fit one):
	// the data pool is never listed whole.
	if _, lists, pages := counting.counts(poolID); lists != 0 || pages != 1 {
		t.Fatalf("rows read with %d lists and %d pages for two groups, want one page", lists, pages)
	}

	evaluate := func(store dataPoolPersistence) []string {
		t.Helper()
		response, err := server.runner.EvaluateEffectiveInputs(EffectiveInputsRequest{ProjectID: storage.DefaultProjectID, Groups: []EffectiveInputsGroupRequest{{ScriptID: scriptID}}}, store)
		if err != nil {
			t.Fatalf("EvaluateEffectiveInputs: %v", err)
		}
		return linkIssueCodes(response)
	}
	unreadable := newCountingPoolStore(store)
	unreadable.listErr = errors.New("disk on fire")
	if codes := evaluate(unreadable); len(codes) != 1 || codes[0] != effectiveInputsIssueLinkUnreadable {
		t.Fatalf("unreadable codes = %v", codes)
	}
	for _, id := range []string{"row-C-100", "row-C-200"} {
		if err := store.DeleteDataPoolRow(id); err != nil {
			t.Fatal(err)
		}
	}
	if codes := evaluate(store); len(codes) != 1 || codes[0] != effectiveInputsIssueLinkEmpty {
		t.Fatalf("empty codes = %v", codes)
	}
	pool, err := store.GetDataPool(poolID)
	if err != nil {
		t.Fatal(err)
	}
	archivedAt := time.Now().UTC()
	pool.ArchivedAt = &archivedAt
	if err := store.SaveDataPool(pool); err != nil {
		t.Fatal(err)
	}
	if codes := evaluate(store); len(codes) != 1 || codes[0] != effectiveInputsIssueLinkArchived {
		t.Fatalf("archived codes = %v", codes)
	}
}

// A binding's data pool column that no active row fills blocks test creation
// and load-model validation and is an effective-inputs issue, as for a link.
// A column the data pool lacks entirely keeps its warning.
func TestBindingColumnWithNoValueBlocks(t *testing.T) {
	server, store := newRuntimeOverrideTestServer(t)
	saveTestDataPool(t, store, "pool-accounts", "Accounts", []string{"id", "tier", "region"},
		map[string]string{"id": "A-1", "tier": " "}, map[string]string{"id": "A-2", "tier": ""})
	binding := storage.ScenarioDataPoolBinding{PoolID: "pool-accounts", Alias: "accounts", AccessMode: "read_only", SelectionStrategy: "sequential"}

	t.Run("a {{data}} read", func(t *testing.T) {
		scriptID := storeLinkedScript(t, server, "script-bound-tier", nil, "/{{data.accounts.tier}}")
		if _, err := server.runner.CreateTest(linkedRunRequest(scriptID, binding)); err == nil || !strings.Contains(err.Error(), `no row has a value for "tier" yet`) {
			t.Fatalf("CreateTest: %v", err)
		}
		stored, _ := server.runner.GetScript(scriptID)
		items, _ := validateLoadModelDataSources(store, storage.DefaultProjectID, []storage.ScenarioDataPoolBinding{binding}, []TestGroup{{Name: "bound", VUsers: 1, script: stored.Script}}, nil, false)
		if !loadModelItemContains(items, "blocked", `no row has a value for "tier" yet`) {
			t.Fatalf("load-model items = %#v", items)
		}
		response, err := server.runner.EvaluateEffectiveInputs(EffectiveInputsRequest{ProjectID: storage.DefaultProjectID, Run: &EffectiveInputsLayer{DataPools: []storage.ScenarioDataPoolBinding{binding}}, Groups: []EffectiveInputsGroupRequest{{ScriptID: scriptID}}}, store)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, issue := range response.Issues {
			if issue.Code == effectiveInputsIssueBindingEmptyCol && issue.Severity == effectiveInputsSeverityError && strings.Contains(issue.Message, `no row has a value for "tier" yet`) {
				found = true
			}
		}
		if !found {
			t.Fatalf("issues = %#v", response.Issues)
		}
	})
	t.Run("a parameter, and a declared column no row carries", func(t *testing.T) {
		script := httpScript("script-bound-param", "Bound param")
		script.ProjectID = storage.DefaultProjectID
		script.Actions[0].Target = "/{{param.region}}"
		script.Parameters = []dsl.Parameter{{Name: "region", Type: "file", DataSource: "accounts", Column: "region", Selection: "sequential", Update: "each_iteration"}}
		if _, err := server.runner.StoreScriptDurable(script); err != nil {
			t.Fatal(err)
		}
		if _, err := server.runner.CreateTest(linkedRunRequest(script.ID, binding)); err == nil || !strings.Contains(err.Error(), `no row has a value for "region" yet`) {
			t.Fatalf("CreateTest: %v", err)
		}
	})
	t.Run("a column the data pool lacks keeps its warning", func(t *testing.T) {
		scriptID := storeLinkedScript(t, server, "script-bound-missing", nil, "/{{data.accounts.id}}/{{data.accounts.nickname}}")
		if _, err := server.runner.CreateTest(linkedRunRequest(scriptID, binding)); err != nil {
			t.Fatalf("CreateTest: %v", err)
		}
	})
}

// A restart that must recompile a stored test reuses the rows it copied for
// its links, and refuses only when the stored script no longer has them.
func TestRestoreRecompileReusesCopiedLinkedRows(t *testing.T) {
	prepare := func(t *testing.T) (*Server, *ManagedTest) {
		server, store, scriptID, poolID := seedLinkedScriptServer(t, "customer_id")
		created, err := server.runner.CreateTest(linkedRunRequest(scriptID))
		if err != nil {
			t.Fatalf("CreateTest: %v", err)
		}
		now := time.Now().UTC()
		if err := store.SaveDataPoolRow(&storage.SharedDataPoolRow{ID: "row-late", PoolID: poolID, Data: map[string]string{"customer_id": "C-LATE"}, CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
		// A snapshot that no longer validates is rebuilt from the library.
		test := &ManagedTest{ID: created.ID, ProjectID: created.ProjectID, TotalVUsers: created.TotalVUsers, Groups: decodeStoredGroups(encodeStoredGroups(created.Groups))}
		test.Groups[0].script.Config.Pacing = dsl.PacingConfig{Type: "start_new_iteration_at_unknown_cadence"}
		return server, test
	}
	t.Run("reuse", func(t *testing.T) {
		server, test := prepare(t)
		if err := server.runner.restoreManagedTestRuntime(test); err != nil {
			t.Fatalf("restoreManagedTestRuntime: %v", err)
		}
		if !test.runtimeSnapshotRepairRequired {
			t.Fatal("the stale snapshot was not recompiled")
		}
		group := test.Groups[0]
		source := compiledSource(t, group, "customers")
		if source.IsDataPoolLink() || !strings.Contains(source.InlineData, "C-100") || strings.Contains(source.InlineData, "C-LATE") {
			t.Fatalf("recompiled source = %#v", source)
		}
		if len(group.LinkedDataPools) != 1 || group.LinkedDataPools[0].RowCount != 2 || group.LinkedDataPools[0].RowsRevision == "" {
			t.Fatalf("linked data pools = %#v", group.LinkedDataPools)
		}
	})
	t.Run("refusal", func(t *testing.T) {
		server, test := prepare(t)
		test.Groups[0].script.DataSources = nil
		if err := server.runner.restoreManagedTestRuntime(test); err == nil || !strings.Contains(err.Error(), `data source "customers" links a data pool whose rows this test did not copy or no longer stores`) {
			t.Fatalf("err = %v", err)
		}
	})
}

// A Command Center runtime-settings edit recompiles the group from its base
// script and keeps the rows the test copied.
func TestRuntimeSettingsEditKeepsCopiedLinkedRows(t *testing.T) {
	server, store, scriptID, poolID := seedLinkedScriptServer(t, "customer_id")
	request := linkedRunRequest(scriptID)
	request.Groups[0].Name = "Buyers"
	created, err := server.runner.CreateTest(request)
	if err != nil {
		t.Fatalf("CreateTest: %v", err)
	}
	now := time.Now().UTC()
	if err := store.SaveDataPoolRow(&storage.SharedDataPoolRow{ID: "row-late", PoolID: poolID, Data: map[string]string{"customer_id": "C-LATE"}, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	revision := mustGroupSettingsRevision(t, server.runner, created.ID, "Buyers")
	if _, err := server.runner.UpdateTestGroupRuntimeSettings(created.ID, "Buyers", revision, &RuntimeSettingsOverride{RunLogic: &dsl.RunLogicConfig{AutoTransactions: "per_action"}}, []string{"run_logic"}); err != nil {
		t.Fatalf("UpdateTestGroupRuntimeSettings: %v", err)
	}
	server.runner.mu.RLock()
	group := server.runner.tests[created.ID].Groups[0]
	server.runner.mu.RUnlock()
	source := compiledSource(t, group, "customers")
	if source.IsDataPoolLink() || !strings.Contains(source.InlineData, "C-100") || strings.Contains(source.InlineData, "C-LATE") {
		t.Fatalf("recompiled source = %#v", source)
	}
	if len(group.LinkedDataPools) != 1 || group.LinkedDataPools[0].RowCount != 2 {
		t.Fatalf("linked data pools = %#v", group.LinkedDataPools)
	}
	if group.script.Config.RunLogic.AutoTransactions != "per_action" {
		t.Fatalf("edit not applied: %#v", group.script.Config.RunLogic)
	}
}

// A draft replay of a script that links another project's data pool is
// refused through the real route.
func TestDraftReplayRefusesAnotherProjectsDataPool(t *testing.T) {
	server, store := newRuntimeOverrideTestServer(t)
	if err := store.SaveProject(&storage.Project{ID: "project-other", Name: "Other"}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := store.SaveDataPool(&storage.SharedDataPool{ID: "pool-foreign", Name: "Foreign", ProjectID: "project-other", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveDataPoolRow(&storage.SharedDataPoolRow{ID: "row-foreign", PoolID: "pool-foreign", Data: map[string]string{"customer_id": "SECRET-1"}, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	script := httpScript("", "Draft")
	script.Actions[0].Target = "/{{data.customers.customer_id}}"
	script.DataSources = []dsl.DataSource{{Name: "customers", Type: dsl.DataSourceTypeDataPool, PoolID: "pool-foreign"}}
	body, err := json.Marshal(ReplayScriptRequest{Script: script})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/scripts/replay", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	server.mux.ServeHTTP(resp, req)
	if resp.Code != http.StatusBadRequest || !strings.Contains(resp.Body.String(), "not in this project") || strings.Contains(resp.Body.String(), "SECRET-1") {
		t.Fatalf("replay: %d %s", resp.Code, resp.Body.String())
	}
}

type validationResponseBody struct {
	Valid     bool `json:"valid"`
	Preflight struct {
		Valid  bool                   `json:"valid"`
		Checks []ReplayPreflightCheck `json:"checks"`
	} `json:"preflight"`
}

func (b validationResponseBody) check(id string) (ReplayPreflightCheck, bool) {
	for _, check := range b.Preflight.Checks {
		if check.ID == id {
			return check, true
		}
	}
	return ReplayPreflightCheck{}, false
}

// Script validation judges a link as a replay start would refuse it, without
// reading its rows: an archived data pool fails replay readiness (the script
// itself still validates), and a readable one says how many active rows it
// has.
func TestScriptValidationJudgesLinksAsReplayDoes(t *testing.T) {
	server, store, scriptID, poolID := seedLinkedScriptServer(t, "customer_id")
	validate := func(path string, payload any) validationResponseBody {
		t.Helper()
		var body []byte
		if payload != nil {
			body, _ = json.Marshal(payload)
		} else {
			body = []byte(`{}`)
		}
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		resp := httptest.NewRecorder()
		server.mux.ServeHTTP(resp, req)
		if resp.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", path, resp.Code, resp.Body.String())
		}
		var decoded validationResponseBody
		if err := json.Unmarshal(resp.Body.Bytes(), &decoded); err != nil {
			t.Fatal(err)
		}
		return decoded
	}

	// It reads no rows: the editor validates drafts as they are edited.
	counting := newCountingPoolStore(store)
	stored0, _ := server.runner.GetScript(scriptID)
	if issues, checks := linkedDataPoolReadiness(counting, stored0.Script); len(issues) != 0 || len(checks) != 1 {
		t.Fatalf("issues=%v checks=%#v", issues, checks)
	}
	if _, lists, pages := counting.counts(poolID); lists != 0 || pages != 1 || counting.countCalls != 0 {
		t.Fatalf("validation read lists=%d pages=%d counts=%d, want one small page", lists, pages, counting.countCalls)
	}
	ready := validate("/api/v1/scripts/"+scriptID+"/validate", nil)
	if !ready.Valid {
		t.Fatal("a script with a readable link does not validate")
	}
	if check, ok := ready.check("linked-data-pool:customers"); !ok || check.Status != "pass" || !strings.Contains(check.Detail, `Replay reads the first active rows of the data pool "Customers"`) {
		t.Fatalf("checks = %#v", ready.Preflight.Checks)
	}

	pool, err := store.GetDataPool(poolID)
	if err != nil {
		t.Fatal(err)
	}
	archivedAt := time.Now().UTC()
	pool.ArchivedAt = &archivedAt
	if err := store.SaveDataPool(pool); err != nil {
		t.Fatal(err)
	}
	stored, _ := server.runner.GetScript(scriptID)
	draft := cloneScriptDefinition(stored.Script)
	draft.ID = ""
	for name, response := range map[string]validationResponseBody{
		"stored": validate("/api/v1/scripts/"+scriptID+"/validate", nil),
		"draft":  validate("/api/v1/scripts/validate", map[string]any{"script": draft}),
	} {
		if response.Preflight.Valid || !response.Valid {
			t.Fatalf("%s: preflight valid=%v script valid=%v, want a refused replay of a valid script", name, response.Preflight.Valid, response.Valid)
		}
		if check, ok := response.check("data_sources"); !ok || check.Status != "fail" || !strings.Contains(check.Detail, "is archived") {
			t.Fatalf("%s: data source check = %#v", name, response.Preflight.Checks)
		}
		if check, ok := response.check("linked-data-pool:customers"); !ok || check.Status != "fail" {
			t.Fatalf("%s: link check = %#v", name, response.Preflight.Checks)
		}
	}
}

// Copied rows reused by a revision or a restart state the comma delimiter
// even when they were copied before it was recorded.
func TestReusedCopiedRowsStateTheirDelimiter(t *testing.T) {
	legacy := dsl.DataSource{Name: "customers", Type: "csv", FirstRowHeader: true, InlineData: "body\n\"a\tb\"\n"}
	group := &TestGroup{
		script:          &dsl.Script{DataSources: []dsl.DataSource{legacy}},
		LinkedDataPools: []LinkedDataPoolUse{{Dataset: "customers", PoolID: "pool-1", PoolName: "Customers", RowCount: 1, Columns: []string{"body"}}},
	}
	frozen, _, ok := frozenLinkedDataPool(group, dsl.DataSource{Name: "customers", Type: dsl.DataSourceTypeDataPool, PoolID: "pool-1"})
	if !ok || frozen.Delimiter != "," {
		t.Fatalf("frozen = %#v", frozen)
	}
	if rows := engineRows(t, frozen); len(rows) != 1 || rows[0]["body"] != "a\tb" {
		t.Fatalf("rows = %#v", rows)
	}
	test := &ManagedTest{DataPools: []storage.ScenarioDataPoolBinding{{Alias: "customers", PoolID: "pool-1", AccessMode: "read_only"}}, Groups: []TestGroup{{sharedDataSources: []dsl.DataSource{legacy}}}}
	snapshot, ok := revisionSharedDataSourceSnapshot(test)
	if !ok || len(snapshot) != 1 || snapshot[0].Delimiter != "," || test.Groups[0].sharedDataSources[0].Delimiter != "" {
		t.Fatalf("snapshot = %#v (source changed: %#v)", snapshot, test.Groups[0].sharedDataSources)
	}
}

// A binding is judged on the rows its run reads: a revision's snapshot, not
// the data pool as this build read it for a link.
func TestBindingValuesAreJudgedOnTheRowsTheRunReads(t *testing.T) {
	script := &dsl.Script{Actions: []dsl.Action{{Name: "a", Type: "request", Target: "/{{data.accounts.tier}}"}}}
	binding := storage.ScenarioDataPoolBinding{Alias: "accounts", PoolID: "pool-a", PoolName: "Accounts", AccessMode: "read_only"}
	filled := dataPoolCSVSource("accounts", "sequential", "tier\ngold\n", []string{"tier"})
	blank := dataPoolCSVSource("accounts", "sequential", "tier\n\" \"\n", []string{"tier"})
	pools := newDataPoolLinkResolver(nil, storage.DefaultProjectID)

	pools.cache["pool-a"] = materializedDataPool{pool: &storage.SharedDataPool{ID: "pool-a", Name: "Accounts"}, inlineData: "tier\n\n", columns: []string{"tier"}, emptyColumns: []string{"tier"}}
	if err := validateBoundDataPoolValues(script, []storage.ScenarioDataPoolBinding{binding}, []dsl.DataSource{filled}, pools); err != nil {
		t.Fatalf("judged on the data pool now, not the snapshot that runs: %v", err)
	}
	pools.cache["pool-a"] = materializedDataPool{pool: &storage.SharedDataPool{ID: "pool-a", Name: "Accounts"}, inlineData: "tier\ngold\n", columns: []string{"tier"}}
	// The snapshot is a copy a test already made: the error says so, and
	// names the remedy that works for it.
	if err := validateBoundDataPoolValues(script, []storage.ScenarioDataPoolBinding{binding}, []dsl.DataSource{blank}, pools); err == nil || !strings.Contains(err.Error(), `none of the rows this test copied from the data pool "Accounts" has a value for it; fill it in and create the test again`) {
		t.Fatalf("snapshot with no value: %v", err)
	}
	// The rows this build read from the data pool can still be filled in.
	pools.cache["pool-a"] = materializedDataPool{pool: &storage.SharedDataPool{ID: "pool-a", Name: "Accounts"}, inlineData: blank.InlineData, columns: []string{"tier"}, emptyColumns: []string{"tier"}}
	if err := validateBoundDataPoolValues(script, []storage.ScenarioDataPoolBinding{binding}, []dsl.DataSource{blank}, pools); err == nil || !strings.Contains(err.Error(), `no row has a value for "tier" yet; fill in its values in Test data`) {
		t.Fatalf("data pool with no value: %v", err)
	}
	// Columns match exactly, as the engine reads them: another spelling is
	// a column the data pool lacks, which only warns.
	spelled := &dsl.Script{Actions: []dsl.Action{{Name: "a", Type: "request", Target: "/{{data.accounts.Tier}}"}}}
	if err := validateBoundDataPoolValues(spelled, []storage.ScenarioDataPoolBinding{binding}, []dsl.DataSource{blank}, pools); err != nil {
		t.Fatalf("another spelling: %v", err)
	}
}

// Rows whose status the database cannot judge (padded with a tab, say) are
// judged by the rule runs use, so replay skips them as a run does.
func TestReplaySkipsRowsWithPaddedInactiveStatuses(t *testing.T) {
	_, store, scriptID, poolID := seedLinkedScriptServer(t, "customer_id")
	now := time.Now().UTC()
	statuses := []string{"disabled\t", "exhausted\n", "\u00a0used\u00a0", "active"}
	rows := make([]*storage.SharedDataPoolRow, len(statuses))
	for i, status := range statuses {
		rows[i] = &storage.SharedDataPoolRow{ID: "odd-" + itoa(i), PoolID: poolID, Data: map[string]string{"customer_id": "C-" + itoa(i)}, Status: status, CreatedAt: now.Add(time.Duration(i) * time.Millisecond), UpdatedAt: now}
	}
	if err := store.(interface {
		BulkReplaceDataPoolRows(string, []*storage.SharedDataPoolRow, bool) error
	}).BulkReplaceDataPoolRows(poolID, rows, true); err != nil {
		t.Fatal(err)
	}
	script, err := store.GetScript(scriptID)
	if err != nil {
		t.Fatal(err)
	}
	resolved, _, issues := resolveReplayDataPoolLinks(store, script)
	if len(issues) != 0 || resolved.DataSources[0].InlineData != "customer_id\nC-3\n" {
		t.Fatalf("issues=%v sample=%q", issues, resolved.DataSources[0].InlineData)
	}
	if count, err := store.(activeDataPoolRowPager).CountActiveDataPoolRows(poolID); err != nil || count != 1 {
		t.Fatalf("active count = %d, %v", count, err)
	}
}

// "First N of M" never says fewer rows exist than replay read and left out,
// even when the count, a second read, sees fewer.
func TestReplaySampleTotalIsNeverBelowTheSample(t *testing.T) {
	_, store, _, poolID := seedLinkedScriptServer(t, "customer_id")
	counting := newCountingPoolStore(store)
	stale := 1
	counting.countOverride = &stale
	// A share both rows fit by estimate but only one fits as CSV, so replay
	// reads one of the two.
	sample := readReplayPoolSample(counting, poolID, storage.DefaultProjectID, 20)
	if !sample.truncated || sample.rows != 1 || !sample.totalKnown || sample.total != 2 {
		t.Fatalf("sample rows=%d truncated=%v total=%d known=%v", sample.rows, sample.truncated, sample.total, sample.totalKnown)
	}
}

// A restart that recompiles a test with a link and bindings runs the rows the
// bindings copied, lets a binding replace a link of its name, and keeps the
// bound rows for the repair write.
func TestRestoreRecompileKeepsBoundRows(t *testing.T) {
	server, store, scriptID, _ := seedLinkedScriptServer(t, "customer_id")
	stored, _ := server.runner.GetScript(scriptID)
	script := cloneScriptDefinition(stored.Script)
	script.Actions = append(script.Actions, dsl.Action{Name: "accounts", Type: "request", Method: "GET", Target: "/accounts/{{data.accounts.id}}"})
	if _, _, err := server.runner.UpdateScriptDurable(scriptID, script); err != nil {
		t.Fatal(err)
	}
	saveTestDataPool(t, store, "pool-accounts-bound", "Accounts", nil, map[string]string{"id": "A-1"})
	saveTestDataPool(t, store, "pool-override-bound", "Override", nil, map[string]string{"customer_id": "O-1"})
	request := linkedRunRequest(scriptID,
		storage.ScenarioDataPoolBinding{PoolID: "pool-accounts-bound", Alias: "accounts", AccessMode: "read_only", SelectionStrategy: "sequential"},
		storage.ScenarioDataPoolBinding{PoolID: "pool-override-bound", Alias: "customers", AccessMode: "read_only", SelectionStrategy: "sequential"},
	)
	created, err := server.runner.CreateTest(request)
	if err != nil {
		t.Fatalf("CreateTest: %v", err)
	}
	// The data pools change after creation; the restart must not read them.
	now := time.Now().UTC()
	if err := store.SaveDataPoolRow(&storage.SharedDataPoolRow{ID: "accounts-late", PoolID: "pool-accounts-bound", Data: map[string]string{"id": "A-LATE"}, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	test := &ManagedTest{ID: created.ID, ProjectID: created.ProjectID, TotalVUsers: created.TotalVUsers, DataPools: cloneScenarioDataPoolBindings(created.DataPools), Groups: decodeStoredGroups(encodeStoredGroups(created.Groups))}
	test.Groups[0].script.Config.Pacing = dsl.PacingConfig{Type: "start_new_iteration_at_unknown_cadence"}
	if err := server.runner.restoreManagedTestRuntime(test); err != nil {
		t.Fatalf("restoreManagedTestRuntime: %v", err)
	}
	if !test.runtimeSnapshotRepairRequired {
		t.Fatal("the stale snapshot was not recompiled")
	}
	check := func(groups []TestGroup) {
		t.Helper()
		group := groups[0]
		if accounts := compiledSource(t, group, "accounts"); !strings.Contains(accounts.InlineData, "A-1") || strings.Contains(accounts.InlineData, "A-LATE") {
			t.Fatalf("accounts = %#v", accounts)
		}
		if customers := compiledSource(t, group, "customers"); customers.IsDataPoolLink() || !strings.Contains(customers.InlineData, "O-1") || strings.Contains(customers.InlineData, "C-100") {
			t.Fatalf("customers = %#v", customers)
		}
		if len(group.LinkedDataPools) != 0 || len(group.sharedDataSources) != 2 {
			t.Fatalf("linked=%#v shared=%#v", group.LinkedDataPools, group.sharedDataSources)
		}
	}
	check(test.Groups)
	// The repair write stores the groups as encodeStoredGroups encodes them.
	check(decodeStoredGroups(encodeStoredGroups(test.Groups)))

	// Bound rows the stored test no longer has are refused, not replaced by
	// the library's datasets.
	lost := &ManagedTest{ID: created.ID, ProjectID: created.ProjectID, TotalVUsers: created.TotalVUsers, DataPools: cloneScenarioDataPoolBindings(created.DataPools), Groups: decodeStoredGroups(encodeStoredGroups(created.Groups))}
	lost.Groups[0].sharedDataSources = nil
	lost.Groups[0].script.Config.Pacing = dsl.PacingConfig{Type: "start_new_iteration_at_unknown_cadence"}
	if err := server.runner.restoreManagedTestRuntime(lost); err == nil || !strings.Contains(err.Error(), "copied rows it no longer stores") {
		t.Fatalf("lost bound rows: %v", err)
	}
}

// Validation refuses a linked data pool with no active row, found without
// counting rows.
func TestLinkReadinessRefusesAnEmptyDataPool(t *testing.T) {
	_, store, scriptID, poolID := seedLinkedScriptServer(t, "customer_id")
	seedRowsWithStatuses(t, store, poolID, 3, 0)
	script, err := store.GetScript(scriptID)
	if err != nil {
		t.Fatal(err)
	}
	counting := newCountingPoolStore(store)
	issues, checks := linkedDataPoolReadiness(counting, script)
	if len(issues) != 1 || !strings.Contains(issues[0], "has no active rows") || len(checks) != 1 || checks[0].Status != "fail" || counting.countCalls != 0 {
		t.Fatalf("issues=%v checks=%#v counts=%d", issues, checks, counting.countCalls)
	}
}

// At the scan limit, rows whose padded inactive status only the Go rule
// judges do not count as more rows: only an active row past the limit makes
// the sample partial.
func TestReplayScanLimitCountsOnlyActiveRowsBeyondIt(t *testing.T) {
	_, store, _, poolID := seedLinkedScriptServer(t, "customer_id")
	seed := func(activeAfter bool) {
		t.Helper()
		now := time.Now().UTC()
		count := replayLinkedScanLimit + 2
		rows := make([]*storage.SharedDataPoolRow, 0, count+1)
		rows = append(rows, &storage.SharedDataPoolRow{ID: "pad-0000000", PoolID: poolID, Data: map[string]string{"customer_id": "FIRST"}, Status: "active", CreatedAt: now, UpdatedAt: now})
		for i := 1; i < count; i++ {
			rows = append(rows, &storage.SharedDataPoolRow{ID: "pad-" + itoa(1000000+i), PoolID: poolID, Data: map[string]string{"customer_id": "P-" + itoa(i)}, Status: "disabled\t", CreatedAt: now.Add(time.Duration(i) * time.Microsecond), UpdatedAt: now})
		}
		if activeAfter {
			rows = append(rows, &storage.SharedDataPoolRow{ID: "pad-9999999", PoolID: poolID, Data: map[string]string{"customer_id": "LAST"}, Status: "active", CreatedAt: now.Add(time.Hour), UpdatedAt: now})
		}
		if err := store.(interface {
			BulkReplaceDataPoolRows(string, []*storage.SharedDataPoolRow, bool) error
		}).BulkReplaceDataPoolRows(poolID, rows, true); err != nil {
			t.Fatal(err)
		}
	}
	seed(false)
	sample := readReplayPoolSample(store, poolID, storage.DefaultProjectID, replayLinkedByteBudget)
	if sample.rows != 1 || sample.truncated || sample.scanCapped {
		t.Fatalf("padded rows past the limit: rows=%d truncated=%v capped=%v", sample.rows, sample.truncated, sample.scanCapped)
	}
	seed(true)
	sample = readReplayPoolSample(store, poolID, storage.DefaultProjectID, replayLinkedByteBudget)
	if sample.rows != 1 || !sample.truncated || !sample.totalKnown || sample.total != 2 {
		t.Fatalf("active row past the limit: rows=%d truncated=%v total=%d", sample.rows, sample.truncated, sample.total)
	}
}

// A draft binding to a data pool with no active rows, or one that cannot be
// read, is an effective-inputs issue, as test creation refuses it.
func TestEffectiveInputsReportsAnEmptyOrUnreadableBoundDataPool(t *testing.T) {
	server, store := newRuntimeOverrideTestServer(t)
	saveTestDataPool(t, store, "pool-bound-empty", "Bound", nil, map[string]string{"id": "1"})
	scriptID := storeLinkedScript(t, server, "script-bound-empty", nil, "/{{data.accounts.id}}")
	binding := storage.ScenarioDataPoolBinding{PoolID: "pool-bound-empty", Alias: "accounts", AccessMode: "read_only", SelectionStrategy: "sequential"}
	evaluate := func(poolStore dataPoolPersistence) string {
		t.Helper()
		response, err := server.runner.EvaluateEffectiveInputs(EffectiveInputsRequest{ProjectID: storage.DefaultProjectID, Run: &EffectiveInputsLayer{DataPools: []storage.ScenarioDataPoolBinding{binding}}, Groups: []EffectiveInputsGroupRequest{{ScriptID: scriptID}}}, poolStore)
		if err != nil {
			t.Fatal(err)
		}
		var messages []string
		for _, issue := range response.Issues {
			if issue.Severity == effectiveInputsSeverityError && issue.Alias == "accounts" {
				messages = append(messages, issue.Message)
			}
		}
		return strings.Join(messages, "; ")
	}
	if got := evaluate(store); got != "" {
		t.Fatalf("a readable data pool: %q", got)
	}
	unreadable := newCountingPoolStore(store)
	unreadable.listErr = errors.New("disk on fire")
	if got := evaluate(unreadable); !strings.Contains(got, `data binding "accounts": its data pool could not be read`) {
		t.Fatalf("unreadable: %q", got)
	}
	if err := store.DeleteDataPoolRow("pool-bound-empty-row-0"); err != nil {
		t.Fatal(err)
	}
	if got := evaluate(store); !strings.Contains(got, `data binding "accounts" binds the data pool "Bound", which has no active rows`) {
		t.Fatalf("empty: %q", got)
	}
}

// Every inline dataset, a bound data pool's rows included, is held to the
// engine's per-dataset limits, and one the engine cannot load is refused
// with the engine's reason.
func TestDataSourceBudgetAppliesPerDatasetLimitsToInlineData(t *testing.T) {
	limits := engine.DataLimits()
	tooManyRecords := dataPoolCSVSource("bound", "sequential", "v\n"+strings.Repeat("a\n", limits.Records), []string{"v"})
	if err := checkDataSourceBudget([]dsl.DataSource{tooManyRecords}, nil); err == nil || !strings.Contains(err.Error(), `data source "bound"`) || !strings.Contains(err.Error(), "record limit") {
		t.Fatalf("records: %v", err)
	}
	wide := dsl.DataSource{Name: "wide", Type: "csv", FirstRowHeader: true, Delimiter: ",", InlineData: strings.Repeat("c,", limits.Columns) + "c\n" + strings.Repeat("1,", limits.Columns) + "1\n"}
	if err := checkDataSourceBudget([]dsl.DataSource{wide}, nil); err == nil || !strings.Contains(err.Error(), "column limit") {
		t.Fatalf("columns: %v", err)
	}
	broken := dsl.DataSource{Name: "events", Type: "jsonl", InlineData: "{not json}\n"}
	if err := checkDataSourceBudget([]dsl.DataSource{broken}, nil); err == nil || !strings.Contains(err.Error(), `data source "events"`) {
		t.Fatalf("unloadable: %v", err)
	}
	small := dsl.DataSource{Name: "small", Type: "csv", FirstRowHeader: true, Delimiter: ",", InlineData: "a,b\n1,2\n"}
	if err := checkDataSourceBudget([]dsl.DataSource{small}, nil); err != nil {
		t.Fatalf("small: %v", err)
	}
}
