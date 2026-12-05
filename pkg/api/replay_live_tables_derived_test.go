package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/livetable"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/storage"
)

func seedReplayDerivationPool(t *testing.T, store *storage.SQLiteStore, rows int) {
	t.Helper()
	if err := store.SaveDataPool(&storage.SharedDataPool{ID: "replay-seed", ProjectID: storage.DefaultProjectID, Name: "Replay seed"}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < rows; i++ {
		if err := store.SaveDataPoolRow(&storage.SharedDataPoolRow{ID: fmt.Sprintf("row-%03d", i), PoolID: "replay-seed", Status: "available", Data: map[string]string{"value": fmt.Sprintf("v%03d", i)}}); err != nil {
			t.Fatal(err)
		}
	}
}

func derivationScript(sources ...dsl.DataSource) *dsl.Script {
	script := httpScript("derive", "Derive")
	script.ProjectID = storage.DefaultProjectID
	script.DataSources = sources
	return script
}

func seededDeclaration(name string, link dsl.LiveTableLink) dsl.DataSource {
	return dsl.DataSource{Name: name, Type: dsl.DataSourceTypeLiveTable, PoolID: "replay-seed", PoolName: "Replay seed", LiveTable: &link}
}

func TestReplayDerivesSeedsForDeclaredTables(t *testing.T) {
	server, store := newAuditTestServer(t)
	defer store.Close()
	seedReplayDerivationPool(t, store, 300)
	script := derivationScript(
		seededDeclaration("work", dsl.LiveTableLink{Selection: "next"}),
		dsl.DataSource{Name: "scratch", Type: dsl.DataSourceTypeLiveTable, Columns: []string{"id", "state"}, LiveTable: &dsl.LiveTableLink{SeedPolicy: "empty"}},
		dsl.DataSource{Name: "users", Type: "csv", InlineData: "id\n1\n", FirstRowHeader: true},
	)
	response := httptest.NewRecorder()
	prepared, ok := server.prepareReplayLiveTables(context.Background(), response, script, nil)
	if !ok {
		t.Fatalf("refused: %d %s", response.Code, response.Body)
	}
	if len(prepared.Seeds) != 2 {
		t.Fatalf("seeds = %+v", prepared.Seeds)
	}
	// Tables with no rows to sample are sized first.
	scratch, work := prepared.Seeds[0], prepared.Seeds[1]
	if work.Alias != "work" || work.Strategy != "next" || len(work.Rows) != replaySandboxMaxRows || strings.Join(work.Columns, ",") != "value" || work.Rows[0].Values["value"] != "v000" || work.Rows[0].ID != "" {
		t.Fatalf("work seed = alias %q strategy %q rows %d columns %v first %+v", work.Alias, work.Strategy, len(work.Rows), work.Columns, work.Rows[0])
	}
	if scratch.Alias != "scratch" || len(scratch.Rows) != 0 || strings.Join(scratch.Columns, ",") != "id,state" {
		t.Fatalf("scratch seed = %+v", scratch)
	}
	if len(prepared.Script.DataSources) != 1 || prepared.Script.DataSources[0].Name != "users" || len(script.DataSources) != 3 {
		t.Fatal("the session copy must drop the declarations and leave the caller's script alone")
	}
	if len(prepared.Checks) != 2 || !strings.Contains(prepared.Checks[1].Detail, `Isolated copy with 256 of 300 rows from the data pool "Replay seed".`) || prepared.Checks[0].Detail != "Isolated empty table with the declared columns." {
		t.Fatalf("checks = %+v", prepared.Checks)
	}
}

func TestReplayProjectTableSeedHasColumnsOnly(t *testing.T) {
	server, store := newAuditTestServer(t)
	defer store.Close()
	createScriptLinkTestProjectTable(t, store, "project-table-orders", "Orders")
	script := derivationScript(dsl.DataSource{Name: "orders", Type: dsl.DataSourceTypeLiveTable, LiveTable: &dsl.LiveTableLink{Scope: "project", ProjectTableID: "project-table-orders"}})
	response := httptest.NewRecorder()
	prepared, ok := server.prepareReplayLiveTables(context.Background(), response, script, nil)
	if !ok {
		t.Fatalf("refused: %d %s", response.Code, response.Body)
	}
	seed := prepared.Seeds[0]
	if len(seed.Rows) != 0 || strings.Join(seed.Columns, ",") != "id" || seed.Profile != livetable.ProfileNative {
		t.Fatalf("project seed = %+v", seed)
	}
	if !strings.Contains(prepared.Checks[0].Detail, "its rows are never read") {
		t.Fatalf("check = %+v", prepared.Checks[0])
	}
}

func TestReplayLiveTableDerivationRefusals(t *testing.T) {
	server, store := newAuditTestServer(t)
	defer store.Close()
	seedReplayDerivationPool(t, store, 2)
	unchosen := seededDeclaration("work", dsl.LiveTableLink{})
	unchosen.PoolID = ""
	many := []dsl.DataSource{}
	for i := 0; i < 5; i++ {
		many = append(many, seededDeclaration(fmt.Sprintf("t%d", i), dsl.LiveTableLink{}))
	}
	undeclared := derivationScript()
	undeclared.Actions = []dsl.Action{{Name: "pop", Type: "live_table", Params: map[string]any{"alias": "other", "operation": "pop"}}}
	for _, tc := range []struct {
		name   string
		script *dsl.Script
		want   string
	}{
		{"unchosen pool", derivationScript(unchosen), `live table "work" has no data pool chosen; choose it in the script editor`},
		{"too many tables", derivationScript(many...), "a replay supports at most 4 isolated live tables; this script needs 5. Use a script shakeout run instead"},
		{"undeclared step alias", undeclared, "configure isolated live table seeds in Debug options before replaying"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response := httptest.NewRecorder()
			_, ok := server.prepareReplayLiveTables(context.Background(), response, tc.script, nil)
			var body struct {
				Error string `json:"error"`
			}
			_ = json.Unmarshal(response.Body.Bytes(), &body)
			if ok || response.Code != http.StatusBadRequest || !strings.Contains(body.Error, tc.want) {
				t.Fatalf("%d %s, want %q", response.Code, response.Body, tc.want)
			}
		})
	}
}

func TestHandMadeSeedWinsOverDeclaration(t *testing.T) {
	server, store := newAuditTestServer(t)
	defer store.Close()
	seedReplayDerivationPool(t, store, 2)
	script := derivationScript(seededDeclaration("Work", dsl.LiveTableLink{Selection: "pop", EmptyPolicy: "skip"}))
	handMade := []engine.LiveTableSandboxSeed{{Alias: "work", Columns: []string{"value"}, Rows: []livetable.Row{{Values: map[string]string{"value": "mine"}}}}}
	response := httptest.NewRecorder()
	prepared, ok := server.prepareReplayLiveTables(context.Background(), response, script, handMade)
	if !ok {
		t.Fatalf("refused: %d %s", response.Code, response.Body)
	}
	if len(prepared.Seeds) != 1 || prepared.Seeds[0].Rows[0].Values["value"] != "mine" || prepared.Seeds[0].Strategy != "pop" || prepared.Seeds[0].EmptyPolicy != "skip" {
		t.Fatalf("seeds = %+v", prepared.Seeds)
	}
	if handMade[0].Strategy != "" {
		t.Fatal("the request's seed was changed")
	}
}

// A draft replay of a script that declares a seeded live table reads a
// sampled row through the replay route, with no hand-made seed.
func TestClassicReplayRunsDerivedLiveTable(t *testing.T) {
	server, store := newAuditTestServer(t)
	defer store.Close()
	t.Cleanup(server.scriptDebug.Close)
	seedReplayDerivationPool(t, store, 2)
	name := registerReplayAPIProtocol(t, func(*protocol.Action) (*protocol.Result, error) { return &protocol.Result{Success: true}, nil })
	script := derivationScript(seededDeclaration("work", dsl.LiveTableLink{}))
	script.Protocol = name
	script.Actions = []dsl.Action{{Name: "Take", Type: "live_table", Params: map[string]any{"alias": "work", "operation": "pop", "result_prefix": "taken"}}}
	body, _ := json.Marshal(map[string]any{"script": script, "project_id": storage.DefaultProjectID})
	request := httptest.NewRequest(http.MethodPost, "/api/v1/scripts/replay", bytes.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	server.mux.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("%d %s", response.Code, response.Body)
	}
	var reply struct {
		Report    *engine.ReplayReport `json:"report"`
		Preflight *ReplayPreflight     `json:"preflight"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	if reply.Report == nil || !reply.Report.Success || reply.Report.FinalVariables["taken.values.value"] != "v000" {
		t.Fatalf("report = %+v", reply.Report)
	}
	found := false
	if reply.Preflight != nil {
		for _, check := range reply.Preflight.Checks {
			found = found || check.ID == "live-table:work"
		}
	}
	if !found {
		t.Fatalf("preflight does not list the derived table: %+v", reply.Preflight)
	}
}

// A wide pool keeps only the columns the script names, so the sample still
// reaches 256 rows; a pool of large values keeps as many rows as the sandbox
// accepts, and the replay is admitted.
func TestReplayDerivedSeedFitsTheSandbox(t *testing.T) {
	server, store := newAuditTestServer(t)
	defer store.Close()
	if err := store.SaveDataPool(&storage.SharedDataPool{ID: "replay-seed", ProjectID: storage.DefaultProjectID, Name: "Replay seed"}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 300; i++ {
		data := map[string]string{}
		for c := 0; c < 40; c++ {
			data[fmt.Sprintf("col%02d", c)] = fmt.Sprintf("value-%03d-%02d", i, c)
		}
		if err := store.SaveDataPoolRow(&storage.SharedDataPoolRow{ID: fmt.Sprintf("row-%03d", i), PoolID: "replay-seed", Status: "available", Data: data}); err != nil {
			t.Fatal(err)
		}
	}
	script := derivationScript(seededDeclaration("work", dsl.LiveTableLink{Selection: "next"}))
	script.Actions = []dsl.Action{{Name: "Read", Type: "request", Method: "GET", Target: "/?a={{data.work.col01}}&b={{data.work.col02}}"}}
	response := httptest.NewRecorder()
	prepared, ok := server.prepareReplayLiveTables(context.Background(), response, script, nil)
	if !ok {
		t.Fatalf("a wide pool must still replay: %d %s", response.Code, response.Body)
	}
	// Without table steps only the columns the script reads are kept, so the
	// sample reaches the row cap.
	if seed := prepared.Seeds[0]; strings.Join(seed.Columns, ",") != "col01,col02" || len(seed.Rows) != replaySandboxMaxRows {
		t.Fatalf("columns %v, rows %d", seed.Columns, len(seed.Rows))
	}
	if err := engine.ValidateLiveTableSandboxSeeds(prepared.Script, prepared.Seeds); err != nil {
		t.Fatalf("the derived seed must fit the sandbox: %v", err)
	}

	// No column named: the pool's own (capped at 32), as many rows as fit.
	script.Actions = []dsl.Action{{Name: "Home", Type: "request", Method: "GET", Target: "/"}}
	response = httptest.NewRecorder()
	prepared, ok = server.prepareReplayLiveTables(context.Background(), response, script, nil)
	if !ok {
		t.Fatalf("a pool of many columns must still replay: %d %s", response.Code, response.Body)
	}
	seed := prepared.Seeds[0]
	if len(seed.Columns) != replaySandboxMaxColumns || len(seed.Rows) == 0 || len(seed.Rows) >= replaySandboxMaxRows {
		t.Fatalf("columns %d, rows %d", len(seed.Columns), len(seed.Rows))
	}
	if err := engine.ValidateLiveTableSandboxSeeds(prepared.Script, prepared.Seeds); err != nil {
		t.Fatalf("the derived seed must fit the sandbox: %v", err)
	}
}

// An isolated seed the author gives in Debug options stands in for a
// declaration whose data pool is not chosen.
func TestHandMadeSeedRescuesAnUnresolvedDeclaration(t *testing.T) {
	server, store := newAuditTestServer(t)
	defer store.Close()
	unchosen := seededDeclaration("work", dsl.LiveTableLink{Selection: "next"})
	unchosen.PoolID = ""
	handMade := []engine.LiveTableSandboxSeed{{Alias: "work", Columns: []string{"value"}, Rows: []livetable.Row{{Values: map[string]string{"value": "mine"}}}}}
	response := httptest.NewRecorder()
	prepared, ok := server.prepareReplayLiveTables(context.Background(), response, derivationScript(unchosen), handMade)
	if !ok || len(prepared.Seeds) != 1 || prepared.Seeds[0].Strategy != "next" {
		t.Fatalf("%v %d %s %+v", ok, response.Code, response.Body, prepared.Seeds)
	}
}

// Table steps may write columns the script never reads; the pool's columns
// stay in the isolated table.
func TestReplayDerivedSeedKeepsPoolColumnsForTableSteps(t *testing.T) {
	server, store := newAuditTestServer(t)
	defer store.Close()
	if err := store.SaveDataPool(&storage.SharedDataPool{ID: "replay-seed", ProjectID: storage.DefaultProjectID, Name: "Replay seed", Columns: []string{"id", "status"}}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveDataPoolRow(&storage.SharedDataPoolRow{ID: "row-1", PoolID: "replay-seed", Status: "available", Data: map[string]string{"id": "1", "status": "new"}}); err != nil {
		t.Fatal(err)
	}
	script := derivationScript(seededDeclaration("work", dsl.LiveTableLink{Selection: "lease"}))
	script.Actions = []dsl.Action{
		{Name: "Read", Type: "request", Method: "GET", Target: "/?id={{data.work.id}}"},
		{Name: "Add", Type: "live_table", Params: map[string]any{"alias": "work", "operation": "push", "values": map[string]any{"status": "done"}}},
	}
	response := httptest.NewRecorder()
	prepared, ok := server.prepareReplayLiveTables(context.Background(), response, script, nil)
	if !ok {
		t.Fatalf("%d %s", response.Code, response.Body)
	}
	if strings.Join(prepared.Seeds[0].Columns, ",") != "id,status" {
		t.Fatalf("columns = %v", prepared.Seeds[0].Columns)
	}
}
